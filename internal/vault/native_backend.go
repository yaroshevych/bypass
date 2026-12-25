package vault

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	gok "github.com/tobischo/gokeepasslib/v3"
	"github.com/tobischo/gokeepasslib/v3/wrappers"
)

const defaultArgon2Iterations = 2

// NativeBackend reads and edits KDBX files in process. It retains the decoded
// database only for the lifetime of an unlocked Database.
type NativeBackend struct{}

// NewBackend creates the in-process KeePass backend.
func NewBackend() *NativeBackend { return &NativeBackend{} }

type nativeState struct {
	mu              sync.Mutex
	db              *gok.Database
	path            string
	protectedLocked bool
	writeBlocked    bool
	lossFields      []string
}

type nativeSelection struct {
	group       *Group
	sourceGroup *Group
	entry       *Entry
}

var nativePathLocks sync.Map

func lockNativePath(path string) func() {
	lock, _ := nativePathLocks.LoadOrStore(path, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

func modelGroup(db *Database, id string) *Group {
	for i := range db.Groups {
		if normalizeUUID(db.Groups[i].UUID) == normalizeUUID(id) {
			return &db.Groups[i]
		}
	}
	return nil
}
func groupWithin(db *Database, candidateID, ancestorID string) bool {
	seen := make(map[string]bool)
	for current := modelGroup(db, candidateID); current != nil; current = modelGroup(db, current.ParentUUID) {
		if normalizeUUID(current.UUID) == normalizeUUID(ancestorID) {
			return true
		}
		if seen[current.UUID] || current.ParentUUID == "" {
			return false
		}
		seen[current.UUID] = true
	}
	return false
}
func modelEntry(db *Database, id string) *Entry {
	for i := range db.Entries {
		if normalizeUUID(db.Entries[i].UUID) == normalizeUUID(id) {
			return &db.Entries[i]
		}
	}
	return nil
}

func (s *nativeState) clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearLocked()
}

func (s *nativeState) clearIfOwner(db *Database) {
	if s == nil || db == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db.nativeOwner {
		s.clearLocked()
		db.nativeOwner = false
	}
	db.native = nil
}

func (s *nativeState) clearLocked() {
	if s.db != nil {
		if !s.protectedLocked {
			_ = s.db.LockProtectedEntries()
			s.protectedLocked = true
		}
		scrubNativeDatabase(s.db)
		s.db = nil
	}
}

func scrubNativeDatabase(db *gok.Database) {
	if db == nil {
		return
	}
	var scrubEntry func(*gok.Entry)
	var scrubGroup func(*gok.Group)
	scrubEntry = func(e *gok.Entry) {
		for i := range e.Values {
			e.Values[i].Value.Content = ""
		}
		for i := range e.Binaries {
			if bin := e.Binaries[i].Find(db); bin != nil {
				clear(bin.Content)
			}
		}
		for h := range e.Histories {
			for i := range e.Histories[h].Entries {
				scrubEntry(&e.Histories[h].Entries[i])
			}
		}
	}
	scrubGroup = func(g *gok.Group) {
		for i := range g.Entries {
			scrubEntry(&g.Entries[i])
		}
		for i := range g.Groups {
			scrubGroup(&g.Groups[i])
		}
	}
	if db.Content != nil {
		if db.Content.Root != nil {
			for i := range db.Content.Root.Groups {
				scrubGroup(&db.Content.Root.Groups[i])
			}
		}
		if db.Content.Meta != nil {
			for i := range db.Content.Meta.Binaries {
				clear(db.Content.Meta.Binaries[i].Content)
			}
			db.Content.RawData = nil
			if db.Content.InnerHeader != nil {
				clear(db.Content.InnerHeader.InnerRandomStreamKey)
				for i := range db.Content.InnerHeader.Binaries {
					clear(db.Content.InnerHeader.Binaries[i].Content)
				}
			}
		}
	}
	if db.Credentials != nil {
		clear(db.Credentials.Passphrase)
		clear(db.Credentials.Key)
		clear(db.Credentials.Windows)
	}
	if db.Header != nil && db.Header.FileHeaders != nil {
		clear(db.Header.FileHeaders.MasterSeed)
		clear(db.Header.FileHeaders.TransformSeed)
		clear(db.Header.FileHeaders.EncryptionIV)
		clear(db.Header.FileHeaders.ProtectedStreamKey)
		clear(db.Header.FileHeaders.StreamStartBytes)
		if db.Header.FileHeaders.KdfParameters != nil {
			clear(db.Header.FileHeaders.KdfParameters.SecretKey)
			clear(db.Header.FileHeaders.KdfParameters.AssocData)
		}
	}
}

func cloneNativeDatabase(db *gok.Database) (*gok.Database, error) {
	if db == nil || db.Credentials == nil {
		return nil, ErrUnlock
	}
	var encrypted bytes.Buffer
	if err := gok.NewEncoder(&encrypted).Encode(db); err != nil {
		return nil, ErrWrite
	}
	defer zero(encrypted.Bytes())
	copyDB, err := gok.NewDatabase()
	if err != nil {
		return nil, ErrWrite
	}
	copyDB.Credentials = &gok.DBCredentials{Passphrase: append([]byte(nil), db.Credentials.Passphrase...), Key: append([]byte(nil), db.Credentials.Key...), Windows: append([]byte(nil), db.Credentials.Windows...)}
	if err := gok.NewDecoder(bytes.NewReader(encrypted.Bytes())).Decode(copyDB); err != nil {
		scrubNativeDatabase(copyDB)
		return nil, ErrWrite
	}
	return copyDB, nil
}

func (s *nativeState) lockProtected() {
	if s != nil && s.db != nil && !s.protectedLocked && s.db.LockProtectedEntries() == nil {
		s.protectedLocked = true
	}
}

func isTOTPSeedField(name string) bool {
	if name == "TOTP Seed" || name == "otp" || name == "TOTP" {
		return true
	}
	return strings.HasPrefix(name, "TimeOtp-Secret-") || strings.HasPrefix(name, "KeePass2TimeOtp-Secret-")
}
func supportedTOTPField(name string) bool {
	if isTOTPSeedField(name) {
		return true
	}
	switch name {
	case "Period", "Digits", "Algorithm", "TimeOtp-Period", "TimeOtp-Step", "KeePass2TimeOtp-Period", "KeePass2TimeOtp-Step", "TimeOtp-Algorithm", "KeePass2TimeOtp-Algorithm":
		return true
	}
	return false
}

// IsTOTPField reports whether a field belongs to a supported TOTP format.
func IsTOTPField(name string) bool { return supportedTOTPField(name) }
func protectTOTPFields(db *gok.Database) {
	var walk func(*gok.Group)
	var protect func(*gok.Entry)
	protect = func(e *gok.Entry) {
		for i := range e.Values {
			if isTOTPSeedField(e.Values[i].Key) {
				e.Values[i].Value.Protected.Bool = true
			}
		}
		for i := range e.Histories {
			for j := range e.Histories[i].Entries {
				protect(&e.Histories[i].Entries[j])
			}
		}
	}
	walk = func(g *gok.Group) {
		for i := range g.Entries {
			protect(&g.Entries[i])
		}
		for i := range g.Groups {
			walk(&g.Groups[i])
		}
	}
	for i := range db.Content.Root.Groups {
		walk(&db.Content.Root.Groups[i])
	}
}

func hasUnsupportedXML(raw []byte, kdbx4 bool) bool {
	return len(unsupportedXMLFields(raw, kdbx4)) > 0
}

func unsupportedXMLFields(raw []byte, kdbx4 bool) []string {
	if len(raw) == 0 {
		return nil
	}
	if kdbx4 {
		offset := 0
		for {
			if len(raw)-offset < 5 {
				return []string{"unrecognized or malformed XML metadata"}
			}
			kind := raw[offset]
			length := uint64(binary.LittleEndian.Uint32(raw[offset+1 : offset+5]))
			offset += 5
			if length > uint64(len(raw)-offset) {
				return []string{"unrecognized or malformed XML metadata"}
			}
			offset += int(length)
			if kind == 0 {
				raw = raw[offset:]
				break
			}
		}
	}
	if !bytes.Contains(raw, []byte("<KeePassFile")) {
		return []string{"unrecognized or malformed XML metadata"}
	}
	// Keep this allowlist tied to the XML model's parent/child structure. A
	// global tag-name allowlist incorrectly treats unsupported fields as safe
	// whenever the same tag is valid somewhere else in KeePass XML.
	knownChildren := map[string]map[string]bool{
		"":                 {"KeePassFile": true},
		"KeePassFile":      {"Meta": true, "Root": true},
		"Meta":             {"Generator": true, "SettingsChanged": true, "HeaderHash": true, "DatabaseName": true, "DatabaseNameChanged": true, "DatabaseDescription": true, "DatabaseDescriptionChanged": true, "DefaultUserName": true, "DefaultUserNameChanged": true, "MaintenanceHistoryDays": true, "Color": true, "MasterKeyChanged": true, "MasterKeyChangeRec": true, "MasterKeyChangeForce": true, "MemoryProtection": true, "CustomIcons": true, "RecycleBinEnabled": true, "RecycleBinUUID": true, "RecycleBinChanged": true, "EntryTemplatesGroup": true, "EntryTemplatesGroupChanged": true, "HistoryMaxItems": true, "HistoryMaxSize": true, "LastSelectedGroup": true, "LastTopVisibleGroup": true, "Binaries": true, "CustomData": true},
		"MemoryProtection": {"ProtectTitle": true, "ProtectUserName": true, "ProtectPassword": true, "ProtectURL": true, "ProtectNotes": true},
		"CustomIcons":      {"Icon": true},
		"Icon":             {"UUID": true, "Data": true, "Name": true, "LastModificationTime": true},
		"Binaries":         {"Binary": true},
		"Binary":           {"Key": true, "Value": true, "ID": true, "Compressed": true},
		"CustomData":       {"Item": true},
		"Item":             {"Key": true, "Value": true, "LastModificationTime": true},
		"Root":             {"Group": true, "DeletedObjects": true},
		"Group":            {"Tags": true, "CustomData": true, "PreviousParentGroup": true, "UUID": true, "Name": true, "Notes": true, "IconID": true, "CustomIconUUID": true, "Times": true, "IsExpanded": true, "DefaultAutoTypeSequence": true, "EnableAutoType": true, "EnableSearching": true, "LastTopVisibleEntry": true, "Entry": true, "Group": true},
		"Entry":            {"QualityCheck": true, "PreviousParentGroup": true, "UUID": true, "IconID": true, "CustomIconUUID": true, "ForegroundColor": true, "BackgroundColor": true, "OverrideURL": true, "Tags": true, "Times": true, "String": true, "AutoType": true, "History": true, "Binary": true, "Binaries": true, "CustomData": true},
		"Times":            {"CreationTime": true, "LastModificationTime": true, "LastAccessTime": true, "ExpiryTime": true, "Expires": true, "UsageCount": true, "LocationChanged": true},
		"String":           {"Key": true, "Value": true},
		"AutoType":         {"Enabled": true, "DataTransferObfuscation": true, "DefaultSequence": true, "Association": true},
		"Association":      {"Window": true, "KeystrokeSequence": true},
		"History":          {"Entry": true},
		"DeletedObjects":   {"DeletedObject": true},
		"DeletedObject":    {"UUID": true, "DeletionTime": true},
	}
	knownAttrs := map[string]bool{"Protected": true, "Compressed": true, "ID": true, "Ref": true}
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var fields []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			fields = append(fields, name)
			seen[name] = true
		}
	}
	type xmlFrame struct {
		name, text, key, title, uuid string
	}
	var stack []xmlFrame
	var parents []string
	entryContext := func() string {
		var title, uuid string
		var groups []string
		for i := range stack {
			switch stack[i].name {
			case "Entry":
				if title == "" {
					title = stack[i].title
				}
				if uuid == "" {
					uuid = stack[i].uuid
				}
			case "Group":
				if stack[i].title != "" {
					groups = append(groups, stack[i].title)
				}
			}
		}
		if title == "" && uuid == "" {
			return ""
		}
		label := title
		if label == "" {
			label = "UUID " + uuid
		} else if uuid != "" {
			label += " (UUID " + uuid + ")"
		}
		if len(groups) > 0 {
			return fmt.Sprintf(" (entry %q in %s)", label, strings.Join(groups, " / "))
		}
		return fmt.Sprintf(" (entry %q)", label)
	}
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			return fields
		}
		if err != nil {
			return []string{"unrecognized or malformed XML metadata"}
		}
		switch item := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(parents) > 0 {
				parent = parents[len(parents)-1]
			}
			if !knownChildren[parent][item.Name.Local] || item.Name.Space != "" {
				name := item.Name.Local
				if name == "PreviousParentGroup" {
					add("PreviousParentGroup (previous parent group metadata)")
				} else {
					path := append(append([]string(nil), parents...), name)
					add("unsupported XML path: " + strings.Join(path, "/") + entryContext())
				}
			}
			for _, attr := range item.Attr {
				if !knownAttrs[attr.Name.Local] || attr.Name.Space != "" {
					add("attribute " + attr.Name.Local)
				}
			}
			parents = append(parents, item.Name.Local)
			stack = append(stack, xmlFrame{name: item.Name.Local})
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(item)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				frame := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				value := strings.TrimSpace(frame.text)
				if len(stack) > 0 {
					parent := &stack[len(stack)-1]
					switch frame.name {
					case "Key":
						parent.key = value
					case "Value":
						if parent.name == "String" && parent.key == "Title" {
							for i := len(stack) - 1; i >= 0; i-- {
								if stack[i].name == "Entry" {
									stack[i].title = value
									break
								}
							}
						}
					case "UUID":
						if parent.name == "Entry" {
							parent.uuid = value
						}
					case "Name":
						if parent.name == "Group" {
							parent.title = value
						}
					}
				}
			}
			if len(parents) > 0 {
				parents = parents[:len(parents)-1]
			}
		}
	}
}

func changeLossOperation(path string, revision [32]byte, change Change) [32]byte {
	h := sha256.New()
	writeConsentString(h, path)
	writeConsentBytes(h, revision[:])
	for _, value := range []string{string(change.Kind), change.EntryUUID, change.GroupUUID, change.SourceGroupUUID, change.NewName, change.TagName, change.AttachmentName} {
		writeConsentString(h, value)
	}
	keys := make([]string, 0, len(change.Values))
	for key := range change.Values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var count [8]byte
	binary.LittleEndian.PutUint64(count[:], uint64(len(keys)))
	writeConsentBytes(h, count[:])
	for _, key := range keys {
		writeConsentString(h, key)
		writeConsentString(h, change.Values[key])
	}
	if change.CustomFields == nil {
		writeConsentBytes(h, []byte{0})
	} else {
		writeConsentBytes(h, []byte{1})
		binary.LittleEndian.PutUint64(count[:], uint64(len(change.CustomFields)))
		writeConsentBytes(h, count[:])
		for _, field := range change.CustomFields {
			writeConsentString(h, field.Name)
			writeConsentString(h, field.Value)
			if field.Protected {
				writeConsentBytes(h, []byte{1})
			} else {
				writeConsentBytes(h, []byte{0})
			}
		}
	}
	if change.PasswordChanged {
		writeConsentBytes(h, []byte{1})
	} else {
		writeConsentBytes(h, []byte{0})
	}
	writeConsentBytes(h, change.Password)
	writeConsentBytes(h, change.AttachmentData)
	if change.AttachmentIndex == nil {
		writeConsentBytes(h, []byte{0})
	} else {
		writeConsentBytes(h, []byte{1})
		binary.LittleEndian.PutUint64(count[:], uint64(*change.AttachmentIndex))
		writeConsentBytes(h, count[:])
	}
	if change.Attachments == nil {
		writeConsentBytes(h, []byte{0})
	} else {
		writeConsentBytes(h, []byte{1})
		binary.LittleEndian.PutUint64(count[:], uint64(len(change.Attachments)))
		writeConsentBytes(h, count[:])
		for _, attachment := range change.Attachments {
			writeConsentString(h, attachment.Name)
			writeConsentString(h, attachment.OriginalName)
			if attachment.OriginalIndex == nil {
				writeConsentBytes(h, []byte{0})
			} else {
				writeConsentBytes(h, []byte{1})
				binary.LittleEndian.PutUint64(count[:], uint64(*attachment.OriginalIndex))
				writeConsentBytes(h, count[:])
			}
			writeConsentBytes(h, attachment.Data)
		}
	}
	var result [32]byte
	copy(result[:], h.Sum(nil))
	return result
}

func credentialLossOperation(path string, revision [32]byte) [32]byte {
	h := sha256.New()
	writeConsentString(h, path)
	writeConsentBytes(h, revision[:])
	writeConsentString(h, "change_credentials")
	var result [32]byte
	copy(result[:], h.Sum(nil))
	return result
}

func writeConsentString(h hash.Hash, value string) { writeConsentBytes(h, []byte(value)) }
func writeConsentBytes(h hash.Hash, value []byte) {
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = h.Write(length[:])
	_, _ = h.Write(value)
}

func (b *NativeBackend) Open(ctx context.Context, path string, creds Credentials) (*Database, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if err := validateCredentials(creds); err != nil {
		return nil, err
	}
	if creds.NoPassword && creds.KeyFile == "" {
		return nil, ErrUnlock
	}
	nativeCreds, err := nativeCredentials(creds)
	if err != nil {
		return nil, ErrUnlock
	}
	return b.openWithNativeCredentials(ctx, path, nativeCreds)
}

// Reload opens the current vault using credentials already held by its unlocked state.
func (b *NativeBackend) Reload(ctx context.Context, db *Database) (*Database, error) {
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	state := db.native
	state.mu.Lock()
	if state.db == nil || state.db.Credentials == nil {
		state.mu.Unlock()
		return nil, ErrUnlock
	}
	c := state.db.Credentials
	creds := &gok.DBCredentials{Passphrase: append([]byte(nil), c.Passphrase...), Key: append([]byte(nil), c.Key...), Windows: append([]byte(nil), c.Windows...)}
	path := state.path
	state.mu.Unlock()
	return b.openWithNativeCredentials(ctx, path, creds)
}

func (b *NativeBackend) openWithNativeCredentials(ctx context.Context, path string, creds *gok.DBCredentials) (*Database, error) {
	native, err := gok.NewDatabase()
	if err != nil {
		return nil, ErrUnlock
	}
	native.Credentials = creds
	canonical, err := canonicalPath(path)
	if err != nil {
		scrubNativeDatabase(native)
		return nil, ErrInvalidPath
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.Mode().IsRegular() {
		scrubNativeDatabase(native)
		return nil, ErrInvalidPath
	}
	before, err := Revision(canonical)
	if err != nil {
		scrubNativeDatabase(native)
		return nil, ErrInvalidPath
	}
	file, err := os.Open(canonical)
	if err != nil {
		scrubNativeDatabase(native)
		return nil, ErrInvalidPath
	}
	defer file.Close()
	if err := gok.NewDecoder(file).Decode(native); err != nil {
		scrubNativeDatabase(native)
		switch {
		case errors.Is(err, gok.ErrUnsupportedKdf):
			return nil, ErrUnsupportedKDF
		case errors.Is(err, gok.ErrCorruptedDatabase):
			return nil, ErrMalformed
		default:
			return nil, ErrUnlock
		}
	}
	if err := native.UnlockProtectedEntries(); err != nil {
		scrubNativeDatabase(native)
		return nil, ErrUnlock
	}
	if err := contextError(ctx); err != nil {
		_ = native.LockProtectedEntries()
		scrubNativeDatabase(native)
		return nil, err
	}
	if native.Content == nil || native.Content.Root == nil || native.Content.Meta == nil {
		scrubNativeDatabase(native)
		return nil, ErrMalformed
	}
	protectTOTPFields(native)
	state := &nativeState{db: native, path: canonical, lossFields: unsupportedXMLFields(native.Content.RawData, native.Header.IsKdbx4())}
	state.writeBlocked = len(state.lossFields) > 0
	db, err := nativeModel(state)
	if err != nil {
		state.clear()
		return nil, err
	}
	if err := native.LockProtectedEntries(); err != nil {
		state.clear()
		return nil, ErrMalformed
	}
	state.protectedLocked = true
	if err := contextError(ctx); err != nil {
		db.Clear()
		return nil, err
	}
	db.Path, db.nativeOwner = canonical, true
	db.Revision, err = Revision(canonical)
	if err != nil || before != db.Revision {
		db.Clear()
		if err != nil {
			return nil, err
		}
		return nil, ErrExternalChanged
	}
	return db, nil
}

// validateNativeUUIDs enforces KeePass's database-wide identity namespace for
// live groups and entries. History entries intentionally reuse their live
// entry's UUID, so snapshots are not included.
func validateNativeUUIDs(db *gok.Database) error {
	if db == nil || db.Content == nil || db.Content.Root == nil {
		return ErrMalformed
	}
	seen := make(map[string]string)
	add := func(id, kind string) error {
		id = normalizeUUID(id)
		if id == "" {
			return fmt.Errorf("%w: missing live %s UUID", ErrMalformed, kind)
		}
		if id == "00000000-0000-0000-0000-000000000000" {
			return fmt.Errorf("%w: all-zero live %s UUID", ErrMalformed, kind)
		}
		if previous, ok := seen[id]; ok {
			return fmt.Errorf("%w: duplicate live %s and %s UUID", ErrMalformed, previous, kind)
		}
		seen[id] = kind
		return nil
	}
	var walk func(*gok.Group) error
	walk = func(group *gok.Group) error {
		if err := add(uuidString(group.UUID), "group"); err != nil {
			return err
		}
		for i := range group.Entries {
			if err := add(uuidString(group.Entries[i].UUID), "entry"); err != nil {
				return err
			}
		}
		for i := range group.Groups {
			if err := walk(&group.Groups[i]); err != nil {
				return err
			}
		}
		return nil
	}
	for i := range db.Content.Root.Groups {
		if err := walk(&db.Content.Root.Groups[i]); err != nil {
			return err
		}
	}
	return nil
}

func nativeCredentials(creds Credentials) (*gok.DBCredentials, error) {
	if creds.NoPassword && creds.KeyFile == "" {
		return nil, ErrUnlock
	}
	result := &gok.DBCredentials{}
	if !creds.NoPassword {
		passwordHash := sha256.Sum256(creds.Password)
		result.Passphrase = append([]byte(nil), passwordHash[:]...)
	}
	if creds.KeyFile != "" {
		key, err := gok.ParseKeyFile(creds.KeyFile)
		if err != nil {
			clear(result.Passphrase)
			return nil, err
		}
		result.Key = key
	}
	return result, nil
}

func nativeModel(state *nativeState) (*Database, error) {
	if state == nil || state.db == nil || state.db.Content == nil || state.db.Content.Root == nil {
		return nil, ErrUnlock
	}
	if err := validateNativeUUIDs(state.db); err != nil {
		return nil, err
	}
	d := &Database{native: state, Name: filepath.Base(state.path), RecycleBinEnabled: state.db.Content.Meta.RecycleBinEnabled.Bool}
	meta := state.db.Content.Meta
	d.Name = meta.DatabaseName
	d.RecycleBinUUID = uuidString(meta.RecycleBinUUID)
	rootGroups := state.db.Content.Root.Groups
	var visit func(g *gok.Group, parent, path string, recycled, inheritedSearch bool)
	visit = func(g *gok.Group, parent, path string, recycled, inheritedSearch bool) {
		id := uuidString(g.UUID)
		if d.RootUUID == "" && parent == "" {
			d.RootUUID = id
		}
		gpath := path
		if parent != "" {
			gpath = strings.TrimSuffix(path, "/") + "/" + g.Name + "/"
		}
		isRecycled := recycled || id == d.RecycleBinUUID
		searchEnabled := inheritedSearch
		if g.EnableSearching.Valid {
			searchEnabled = g.EnableSearching.Bool
		}
		d.Groups = append(d.Groups, Group{UUID: id, ParentUUID: parent, Path: gpath, Name: g.Name, Recycled: isRecycled, SearchEnabled: searchEnabled})
		for i := range g.Entries {
			e := &g.Entries[i]
			d.Entries = append(d.Entries, nativeEntry(e, id, gpath, isRecycled, false))
		}
		for i := range g.Groups {
			visit(&g.Groups[i], id, gpath, isRecycled, searchEnabled)
		}
	}
	for i := range rootGroups {
		visit(&rootGroups[i], "", "/", false, true)
	}
	if d.RootUUID == "" {
		return nil, ErrMalformed
	}
	return d, nil
}

func databaseHasTag(db *Database, name string) bool {
	for _, entry := range db.Entries {
		for _, tag := range entry.Tags {
			if tag == name {
				return true
			}
		}
	}
	return false
}

func renameNativeTag(db *gok.Database, oldName, newName string) {
	var renameEntry func(*gok.Entry)
	renameEntry = func(entry *gok.Entry) {
		tags := splitTags(entry.Tags)
		changed := false
		seen := make(map[string]bool, len(tags))
		updated := make([]string, 0, len(tags))
		for _, tag := range tags {
			if tag == oldName {
				tag = newName
				changed = true
			}
			if !seen[tag] {
				seen[tag] = true
				updated = append(updated, tag)
			}
		}
		if changed {
			entry.Tags = strings.Join(updated, ", ")
			entry.Times.LastModificationTime = nativeTimestamp()
		}
	}
	var renameGroup func(*gok.Group)
	renameGroup = func(group *gok.Group) {
		for i := range group.Entries {
			renameEntry(&group.Entries[i])
		}
		for i := range group.Groups {
			renameGroup(&group.Groups[i])
		}
	}
	for i := range db.Content.Root.Groups {
		renameGroup(&db.Content.Root.Groups[i])
	}
}

func uuidString(id gok.UUID) string { raw, _ := id.MarshalText(); return normalizeUUID(string(raw)) }

func nativeEntry(e *gok.Entry, gid, path string, recycled, details bool) Entry {
	created, modified, expires := time.Time{}, time.Time{}, time.Time{}
	if e.Times.CreationTime != nil {
		created = e.Times.CreationTime.Time
	}
	if e.Times.LastModificationTime != nil {
		modified = e.Times.LastModificationTime.Time
	}
	if e.Times.ExpiryTime != nil {
		expires = e.Times.ExpiryTime.Time
	}
	out := Entry{UUID: uuidString(e.UUID), GroupUUID: gid, GroupPath: path, Recycled: recycled, Created: created, Modified: modified, Expires: expires, ExpiryEnabled: e.Times.Expires.Bool, DetailsLoaded: details, Tags: splitTags(e.Tags)}
	for _, bin := range e.Binaries {
		out.AttachmentNames = append(out.AttachmentNames, bin.Name)
	}
	for _, v := range e.Values {
		if v.Key == "Password" {
			out.HasPassword = v.Value.Content != ""
		}
		if isTOTPSeedField(v.Key) {
			out.HasTOTP = v.Value.Content != ""
		}
		if v.Key == "Period" || v.Key == "TimeOtp-Period" || v.Key == "TimeOtp-Step" || v.Key == "KeePass2TimeOtp-Period" || v.Key == "KeePass2TimeOtp-Step" {
			var p int
			_, _ = fmt.Sscan(v.Value.Content, &p)
			out.TOTPPeriodSeconds = p
		}
		if details || (!v.Value.Protected.Bool && standardField(v.Key)) {
			out.Fields = append(out.Fields, Field{Name: v.Key, Value: v.Value.Content, Protected: v.Value.Protected.Bool})
		}
	}
	if out.TOTPPeriodSeconds == 0 {
		for _, v := range e.Values {
			if v.Key == "otp" || v.Key == "TOTP" {
				if parsed, err := url.Parse(v.Value.Content); err == nil {
					_, _ = fmt.Sscan(parsed.Query().Get("period"), &out.TOTPPeriodSeconds)
				}
			}
		}
	}
	for _, history := range e.Histories {
		for i := range history.Entries {
			out.HistoryCount++
			snapshot := nativeEntry(&history.Entries[i], gid, path, recycled, true)
			snapshot.HistoryCount = 0
			snapshot.History = nil
			out.History = append(out.History, snapshot)
		}
	}
	if !details {
		out.DetailsLoaded = false
	}
	return out
}

func standardField(key string) bool {
	switch key {
	case "Title", "UserName", "URL", "Email", "Notes":
		return true
	}
	return false
}

func findNativeEntry(db *gok.Database, id string) (*gok.Group, *gok.Entry) {
	var walk func(*gok.Group) (*gok.Group, *gok.Entry)
	walk = func(g *gok.Group) (*gok.Group, *gok.Entry) {
		for i := range g.Entries {
			if uuidString(g.Entries[i].UUID) == normalizeUUID(id) {
				return g, &g.Entries[i]
			}
		}
		for i := range g.Groups {
			if pg, e := walk(&g.Groups[i]); e != nil {
				return pg, e
			}
		}
		return nil, nil
	}
	for i := range db.Content.Root.Groups {
		if g, e := walk(&db.Content.Root.Groups[i]); e != nil {
			return g, e
		}
	}
	return nil, nil
}

func findNativeGroup(db *gok.Database, id string) *gok.Group {
	var walk func(*gok.Group) *gok.Group
	walk = func(g *gok.Group) *gok.Group {
		if uuidString(g.UUID) == normalizeUUID(id) {
			return g
		}
		for i := range g.Groups {
			if got := walk(&g.Groups[i]); got != nil {
				return got
			}
		}
		return nil
	}
	for i := range db.Content.Root.Groups {
		if got := walk(&db.Content.Root.Groups[i]); got != nil {
			return got
		}
	}
	return nil
}

func (b *NativeBackend) ResolveField(ctx context.Context, db *Database, _ Credentials, entryID, field string) ([]byte, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if field == "TOTP" {
		result, err := b.TOTP(ctx, db, Credentials{}, entryID)
		return result.Code, err
	}
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrUnlock
	}
	_, e := findNativeEntry(s.db, entryID)
	if e == nil {
		return nil, ErrUnsupported
	}
	if s.protectedLocked {
		if err := s.db.UnlockProtectedEntries(); err != nil {
			return nil, ErrMalformed
		}
		s.protectedLocked = false
	}
	defer s.lockProtected()
	_, e = findNativeEntry(s.db, entryID)
	for _, v := range e.Values {
		if v.Key == field {
			return []byte(v.Value.Content), nil
		}
	}
	return nil, ErrUnsupported
}

func (b *NativeBackend) EntryDetails(ctx context.Context, db *Database, entryID string) ([]Field, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrUnlock
	}
	_, e := findNativeEntry(s.db, entryID)
	if e == nil {
		return nil, ErrUnsupported
	}
	if s.protectedLocked {
		if err := s.db.UnlockProtectedEntries(); err != nil {
			return nil, ErrMalformed
		}
		s.protectedLocked = false
	}
	defer s.lockProtected()
	_, e = findNativeEntry(s.db, entryID)
	out := make([]Field, 0, len(e.Values))
	for _, v := range e.Values {
		out = append(out, Field{Name: v.Key, Value: v.Value.Content, Protected: v.Value.Protected.Bool})
	}
	return out, nil
}

func (b *NativeBackend) Generate(ctx context.Context, length int) ([]byte, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if length < 1 || length > maxGeneratedPasswordLength {
		return nil, ErrUnsupported
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*()-_=+"
	buf := make([]byte, length)
	if _, err := io.ReadFull(randReader{}, buf); err != nil {
		return nil, ErrWrite
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return buf, nil
}

type randReader struct{}

func (randReader) Read(p []byte) (int, error) { return rand.Read(p) }

func (b *NativeBackend) CreateWithOptions(ctx context.Context, path string, creds Credentials, options CreateOptions) (*Database, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if creds.YubiKey != "" {
		return nil, ErrUnsupported
	}
	if err := validateNewCredentials(creds); err != nil {
		return nil, err
	}
	if options.DecryptionTimeMS != 0 && (options.DecryptionTimeMS < minKDFMillis || options.DecryptionTimeMS > maxKDFMillis) {
		return nil, ErrUnsupported
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, ErrInvalidPath
	}
	if _, err = os.Lstat(abs); err == nil {
		return nil, ErrAlreadyExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, ErrInvalidPath
	}
	db, err := gok.NewDatabase(gok.WithDatabaseKDBXVersion4())
	if err != nil {
		return nil, ErrWrite
	}
	defer scrubNativeDatabase(db)
	if options.DecryptionTimeMS > 0 && db.Header.FileHeaders.KdfParameters != nil {
		iterations := uint64(options.DecryptionTimeMS) * defaultArgon2Iterations / uint64(minKDFMillis)
		if iterations == 0 {
			iterations = 1
		}
		db.Header.FileHeaders.KdfParameters.Iterations = iterations
	}
	db.Credentials, err = nativeCredentials(creds)
	if err != nil {
		return nil, ErrUnlock
	}
	db.Content.Root.Groups = nil
	root, err := gok.NewGroup()
	if err != nil {
		return nil, ErrWrite
	}
	root.Name = "Passwords"
	bin, err := gok.NewGroup()
	if err != nil {
		return nil, ErrWrite
	}
	bin.Name = "Recycle Bin"
	root.Groups = append(root.Groups, bin)
	db.Content.Root.Groups = append(db.Content.Root.Groups, root)
	db.Content.Meta.RecycleBinEnabled.Bool = true
	db.Content.Meta.RecycleBinUUID = bin.UUID
	db.Content.Meta.DatabaseName = filepath.Base(abs)
	if err := writeNativeFileExclusive(abs, db); err != nil {
		return nil, err
	}
	if err := os.Chmod(abs, 0600); err != nil {
		return nil, ErrWrite
	}
	return b.Open(ctx, abs, creds)
}

func writeNativeFile(ctx context.Context, path string, db *gok.Database, mode os.FileMode, expected [32]byte) ([32]byte, error) {
	var saved [32]byte
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".bypass-vault-*.kdbx")
	if err != nil {
		return saved, ErrWrite
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(mode.Perm()); err != nil {
		return saved, ErrWrite
	}
	digest := sha256.New()
	if err := gok.NewEncoder(io.MultiWriter(tmp, digest)).Encode(db); err != nil {
		return saved, ErrWrite
	}
	if err := tmp.Sync(); err != nil {
		return saved, ErrWrite
	}
	if err := tmp.Close(); err != nil {
		return saved, ErrWrite
	}
	if err := publishNativeFile(ctx, name, path, expected); err != nil {
		return saved, err
	}
	copy(saved[:], digest.Sum(nil))
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return saved, nil
}

// Encoding and syncing can take long enough for a different writer to finish.
// Check the original again immediately before replacing it.
func publishNativeFile(ctx context.Context, staged, path string, expected [32]byte) error {
	current, err := Revision(path)
	if err != nil || current != expected {
		return ErrExternalChanged
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := os.Rename(staged, path); err != nil {
		return ErrWrite
	}
	return nil
}

func writeNativeFileExclusive(path string, db *gok.Database) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".bypass-vault-create-*.kdbx")
	if err != nil {
		return ErrWrite
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	if err := file.Chmod(0600); err != nil {
		return ErrWrite
	}
	if err := gok.NewEncoder(file).Encode(db); err != nil {
		return ErrWrite
	}
	if err := file.Sync(); err != nil {
		return ErrWrite
	}
	if err := file.Close(); err != nil {
		return ErrWrite
	}
	if err := os.Link(file.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrAlreadyExists
		}
		return ErrWrite
	}
	if directory, err := os.Open(dir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

func (b *NativeBackend) Apply(ctx context.Context, db *Database, _ Credentials, change Change, backupDir string) (*Database, error) {
	if db == nil || db.native == nil {
		return nil, ErrWrite
	}
	if err := validateChange(change); err != nil {
		return nil, err
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	releasePath := lockNativePath(s.path)
	defer releasePath()
	if s.db == nil {
		return nil, ErrUnlock
	}
	if s.writeBlocked && !change.AllowDataLoss {
		return nil, &DataLossError{Fields: append([]string(nil), s.lossFields...), Path: s.path, Revision: db.Revision, Operation: changeLossOperation(s.path, db.Revision, change)}
	}
	if s.writeBlocked {
		expected := changeLossOperation(s.path, db.Revision, change)
		if subtle.ConstantTimeCompare(change.DataLossConsent[:], expected[:]) != 1 {
			return nil, &DataLossError{Fields: append([]string(nil), s.lossFields...), Path: s.path, Revision: db.Revision, Operation: expected}
		}
	}
	current, err := Revision(s.path)
	if err != nil {
		return nil, ErrInvalidPath
	}
	if subtle.ConstantTimeCompare(current[:], db.Revision[:]) != 1 {
		return nil, ErrExternalChanged
	}
	selection := nativeSelection{}
	if change.GroupUUID != "" {
		selection.group = modelGroup(db, change.GroupUUID)
	}
	if change.SourceGroupUUID != "" {
		selection.sourceGroup = modelGroup(db, change.SourceGroupUUID)
	}
	if change.EntryUUID != "" {
		selection.entry = modelEntry(db, change.EntryUUID)
	}
	switch change.Kind {
	case AddEntry, CreateGroup, MoveEntry:
		if selection.group == nil || selection.group.Recycled {
			return nil, ErrUnsupported
		}
	case MoveGroup:
		if selection.group == nil || selection.group.Recycled || selection.sourceGroup == nil || selection.sourceGroup.UUID == db.RootUUID || selection.sourceGroup.ParentUUID == selection.group.UUID || groupWithin(db, selection.group.UUID, selection.sourceGroup.UUID) {
			return nil, ErrUnsupported
		}
	case EditEntry, AddAttachment, ReplaceAttachment, RemoveAttachment:
		if selection.entry == nil {
			return nil, ErrUnsupported
		}
	case DeleteEntry:
		if selection.entry == nil {
			return nil, ErrUnsupported
		}
		if db.RecycleBinEnabled && !selection.entry.Recycled && findNativeGroup(s.db, db.RecycleBinUUID) == nil {
			return nil, ErrUnsupported
		}
	case DeleteGroup, PrepareDeleteGroup:
		if selection.group == nil || selection.group.UUID == db.RootUUID {
			return nil, ErrUnsupported
		}
	case RenameGroup:
		if selection.group == nil || selection.group.Recycled {
			return nil, ErrUnsupported
		}
	case PrepareRecycleBin:
		if change.EntryUUID == "" && change.GroupUUID == "" {
			return nil, ErrUnsupported
		}
	case RenameTag:
		if !databaseHasTag(db, change.TagName) {
			return nil, ErrUnsupported
		}
	}
	if change.Kind == PrepareRecycleBin {
		if !db.RecycleBinEnabled || findNativeGroup(s.db, db.RecycleBinUUID) == nil {
			return nil, ErrUnsupported
		}
		db.RecycleBinVerified = true
		return db.Clone(), nil
	}
	if change.Kind == PrepareDeleteGroup {
		if !db.RecycleBinEnabled || selection.group.Recycled || findNativeGroup(s.db, db.RecycleBinUUID) == nil {
			return nil, ErrUnsupported
		}
		plan := &GroupDeletePlan{GroupUUID: selection.group.UUID, GroupName: selection.group.Name, Revision: db.Revision}
		countNativeGroup(selection.group.UUID, db, &plan.TargetEntries, &plan.TargetGroups)
		plan.TargetGroups++ // Include the selected group itself in the confirmation count.
		db.RecycleBinVerified = true
		db.GroupDeletePlan = plan
		next := db.Clone()
		next.GroupDeletePlan = plan
		return next, nil
	}
	if db.RecycleBinEnabled && !db.RecycleBinVerified && change.Kind == DeleteGroup && !selection.group.Recycled {
		return nil, ErrUnsupported
	}
	if err := backupVault(s.path, backupDir); err != nil {
		return nil, ErrBackup
	}
	originalDB := s.db
	candidate, err := cloneNativeDatabase(originalDB)
	if err != nil {
		return nil, err
	}
	s.db = candidate
	s.protectedLocked = true
	committed := false
	defer func() {
		if !committed {
			s.db = originalDB
			s.protectedLocked = true
			scrubNativeDatabase(candidate)
		}
	}()
	if s.protectedLocked {
		if err := s.db.UnlockProtectedEntries(); err != nil {
			return nil, ErrWrite
		}
		s.protectedLocked = false
	}
	valuesLocked := false
	defer func() {
		if !valuesLocked && s.db != nil {
			s.lockProtected()
		}
	}()
	switch change.Kind {
	case AddEntry:
		if change.Values["Title"] == "" {
			return nil, ErrUnsupported
		}
		g := findNativeGroup(s.db, change.GroupUUID)
		if g == nil {
			return nil, ErrUnsupported
		}
		e, err := gok.NewEntry()
		if err != nil {
			return nil, ErrWrite
		}
		fillNativeValues(&e, s.db, change.Values)
		for _, field := range change.CustomFields {
			setNativeValue(&e, field.Name, field.Value, field.Protected)
		}
		if change.PasswordChanged || len(change.Password) > 0 {
			setNativeValue(&e, "Password", string(change.Password), true)
		}
		if err := applyEntryAttachments(s.db, &e, change.Attachments); err != nil {
			return nil, err
		}
		g.Entries = append(g.Entries, e)
	case EditEntry:
		_, e := findNativeEntry(s.db, change.EntryUUID)
		if e == nil {
			return nil, ErrUnsupported
		}
		snapshot, err := e.Clone()
		if err != nil {
			return nil, ErrWrite
		}
		snapshot.UUID = e.UUID
		snapshot.Histories = nil
		if len(e.Histories) == 0 {
			e.Histories = append(e.Histories, gok.History{})
		}
		h := &e.Histories[len(e.Histories)-1]
		h.Entries = append(h.Entries, snapshot)
		if err := trimNativeHistory(s.db, e); err != nil {
			return nil, err
		}
		e.Times.LastModificationTime = nativeTimestamp()
		fillNativeValues(e, s.db, change.Values)
		if change.CustomFields != nil {
			for i := range e.Values {
				key := e.Values[i].Key
				if key != "Title" && key != "UserName" && key != "Password" && key != "URL" && key != "Email" && key != "Notes" && !supportedTOTPField(key) {
					e.Values[i].Key = ""
				}
			}
			filtered := e.Values[:0]
			for _, value := range e.Values {
				if value.Key != "" {
					filtered = append(filtered, value)
				}
			}
			e.Values = filtered
			for _, field := range change.CustomFields {
				setNativeValue(e, field.Name, field.Value, field.Protected)
			}
		}
		if change.PasswordChanged {
			setNativeValue(e, "Password", string(change.Password), true)
		}
		if err := applyEntryAttachments(s.db, e, change.Attachments); err != nil {
			return nil, err
		}
	case MoveEntry:
		sg, e := findNativeEntry(s.db, change.EntryUUID)
		dg := findNativeGroup(s.db, change.GroupUUID)
		if sg == nil || e == nil || dg == nil {
			return nil, ErrUnsupported
		}
		moved := *e
		moved.Times.LocationChanged = nativeTimestamp()
		removeNativeEntry(sg, e)
		dg.Entries = append(dg.Entries, moved)
	case MoveGroup:
		g := findNativeGroup(s.db, change.SourceGroupUUID)
		if g == nil {
			return nil, ErrUnsupported
		}
		parentUUID := selection.sourceGroup.ParentUUID
		moved := *g
		moved.Times.LocationChanged = nativeTimestamp()
		if parentUUID == "" {
			if !removeNativeRootGroup(s.db, g) {
				return nil, ErrUnsupported
			}
		} else {
			parent := findNativeGroup(s.db, parentUUID)
			if parent == nil {
				return nil, ErrUnsupported
			}
			removeNativeGroup(parent, g)
		}
		destination := findNativeGroup(s.db, change.GroupUUID)
		if destination == nil {
			return nil, ErrUnsupported
		}
		destination.Groups = append(destination.Groups, moved)
	case DeleteEntry:
		g, e := findNativeEntry(s.db, change.EntryUUID)
		if g == nil || e == nil {
			return nil, ErrUnsupported
		}
		if db.RecycleBinEnabled && !selection.entry.Recycled {
			bin := findNativeGroup(s.db, db.RecycleBinUUID)
			if bin == nil {
				return nil, ErrUnsupported
			}
			moved := *e
			moved.Times.LocationChanged = nativeTimestamp()
			removeNativeEntry(g, e)
			bin.Entries = append(bin.Entries, moved)
		} else {
			recordNativeDeletion(s.db.Content.Root, e.UUID)
			removeNativeEntry(g, e)
		}
	case CreateGroup:
		if strings.TrimSpace(change.NewName) == "" || strings.ContainsAny(change.NewName, "\r\n\x00") {
			return nil, ErrUnsupported
		}
		g := findNativeGroup(s.db, change.GroupUUID)
		if g == nil {
			return nil, ErrUnsupported
		}
		child, err := gok.NewGroup()
		if err != nil {
			return nil, ErrWrite
		}
		child.Name = change.NewName
		g.Groups = append(g.Groups, child)
	case RenameGroup:
		g := findNativeGroup(s.db, change.GroupUUID)
		if g == nil || selection.group.Recycled {
			return nil, ErrUnsupported
		}
		g.Name = change.NewName
		g.Times.LastModificationTime = nativeTimestamp()
	case RenameTag:
		renameNativeTag(s.db, change.TagName, change.NewName)
	case DeleteGroup:
		g := findNativeGroup(s.db, change.GroupUUID)
		if g == nil || selection.group.UUID == db.RootUUID {
			return nil, ErrUnsupported
		}
		parent := findNativeGroup(s.db, selection.group.ParentUUID)
		rootLevel := selection.group.ParentUUID == ""
		if !rootLevel && parent == nil {
			return nil, ErrUnsupported
		}
		if db.RecycleBinEnabled && !selection.group.Recycled {
			if db.GroupDeletePlan == nil || db.GroupDeletePlan.GroupUUID != change.GroupUUID || db.GroupDeletePlan.Revision != db.Revision {
				return nil, ErrUnsupported
			}
			moved := *g
			moved.Times.LocationChanged = nativeTimestamp()
			if rootLevel {
				removeNativeRootGroup(s.db, g)
			} else {
				removeNativeGroup(parent, g)
			}
			// Removing a sibling can shift the recycle bin in its parent slice.
			bin := findNativeGroup(s.db, db.RecycleBinUUID)
			if bin == nil {
				return nil, ErrUnsupported
			}
			bin.Groups = append(bin.Groups, moved)
		} else {
			recordDeletedGroup(s.db.Content.Root, g)
			if rootLevel {
				removeNativeRootGroup(s.db, g)
			} else {
				removeNativeGroup(parent, g)
			}
		}
	case AddAttachment, ReplaceAttachment, RemoveAttachment:
		_, e := findNativeEntry(s.db, change.EntryUUID)
		if e == nil {
			return nil, ErrUnsupported
		}
		e.Times.LastModificationTime = nativeTimestamp()
		if change.Kind == AddAttachment || change.Kind == ReplaceAttachment {
			if change.Kind == ReplaceAttachment {
				i, err := selectedAttachmentIndex(e, change)
				if err != nil {
					return nil, err
				}
				e.Binaries = append(e.Binaries[:i], e.Binaries[i+1:]...)
			}
			bin := s.db.AddBinary(change.AttachmentData)
			e.Binaries = append(e.Binaries, bin.CreateReference(change.AttachmentName))
		} else {
			i, err := selectedAttachmentIndex(e, change)
			if err != nil {
				return nil, err
			}
			e.Binaries = append(e.Binaries[:i], e.Binaries[i+1:]...)
		}
	}
	if err := s.db.LockProtectedEntries(); err != nil {
		return nil, ErrWrite
	}
	s.protectedLocked = true
	valuesLocked = true
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	current, err = Revision(s.path)
	if err != nil || subtle.ConstantTimeCompare(current[:], db.Revision[:]) != 1 {
		return nil, ErrExternalChanged
	}
	info, err := os.Stat(s.path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrInvalidPath
	}
	if err := validateNativeUUIDs(s.db); err != nil {
		return nil, err
	}
	saved, err := writeNativeFile(ctx, s.path, s.db, info.Mode(), db.Revision)
	if err != nil {
		return nil, err
	}
	committed = true
	s.writeBlocked = false
	s.lossFields = nil
	scrubNativeDatabase(originalDB)
	fresh, err := b.modelUnderLock(db)
	if err != nil {
		return nil, err
	}
	fresh.Revision = saved
	fresh.Path = s.path
	// The returned model inherits ownership from its input. Session snapshots
	// borrow native state, so a result built from one must also remain borrowed
	// until the live session accepts it. Direct writers pass the owning model and
	// continue transferring ownership to the result.
	fresh.nativeOwner = db.nativeOwner
	db.nativeOwner = false
	return fresh, nil
}

func (b *NativeBackend) modelUnderLock(old *Database) (*Database, error) {
	s := old.native
	if err := s.db.UnlockProtectedEntries(); err != nil {
		return nil, ErrMalformed
	}
	s.protectedLocked = false
	model, err := nativeModel(s)
	if lockErr := s.db.LockProtectedEntries(); lockErr != nil {
		if model != nil {
			model.Clear()
		}
		return nil, ErrMalformed
	}
	s.protectedLocked = true
	return model, err
}
func setNativeValue(e *gok.Entry, key, value string, protected bool) {
	if key == "Tags" {
		e.Tags = value
		return
	}
	if key == "Password" || isTOTPSeedField(key) {
		protected = true
	}
	for i := range e.Values {
		if e.Values[i].Key == key {
			e.Values[i].Value.Content = value
			e.Values[i].Value.Protected.Bool = protected
			return
		}
	}
	e.Values = append(e.Values, gok.ValueData{Key: key, Value: gok.V{Content: value, Protected: wrapperBool(protected)}})
}
func wrapperBool(v bool) (out wrappers.BoolWrapper) { out.Bool = v; return }
func nativeFieldProtected(db *gok.Database, key string) bool {
	if db == nil || db.Content == nil || db.Content.Meta == nil {
		return false
	}
	protection := db.Content.Meta.MemoryProtection
	switch key {
	case "Title":
		return protection.ProtectTitle.Bool
	case "UserName":
		return protection.ProtectUserName.Bool
	case "Password":
		return protection.ProtectPassword.Bool
	case "URL":
		return protection.ProtectURL.Bool
	case "Notes":
		return protection.ProtectNotes.Bool
	default:
		return false
	}
}

func fillNativeValues(e *gok.Entry, db *gok.Database, values map[string]string) {
	for key, val := range values {
		protected := false
		found := false
		for _, existing := range e.Values {
			if existing.Key == key {
				protected = existing.Value.Protected.Bool
				found = true
				break
			}
		}
		if !found {
			protected = nativeFieldProtected(db, key)
		}
		setNativeValue(e, key, val, protected)
	}
}
func nativeTimestamp() *wrappers.TimeWrapper {
	now := wrappers.Now()
	return &now
}

func recordNativeDeletion(root *gok.RootData, id gok.UUID) {
	root.DeletedObjects = append(root.DeletedObjects, gok.DeletedObjectData{UUID: id, DeletionTime: nativeTimestamp()})
}

func recordDeletedGroup(root *gok.RootData, group *gok.Group) {
	recordNativeDeletion(root, group.UUID)
	for i := range group.Entries {
		recordNativeDeletion(root, group.Entries[i].UUID)
	}
	for i := range group.Groups {
		recordDeletedGroup(root, &group.Groups[i])
	}
}

func removeNativeEntry(g *gok.Group, e *gok.Entry) {
	for i := range g.Entries {
		if &g.Entries[i] == e {
			g.Entries = append(g.Entries[:i], g.Entries[i+1:]...)
			return
		}
	}
}
func removeNativeGroup(p, g *gok.Group) {
	for i := range p.Groups {
		if &p.Groups[i] == g {
			p.Groups = append(p.Groups[:i], p.Groups[i+1:]...)
			return
		}
	}
}
func removeNativeRootGroup(db *gok.Database, g *gok.Group) bool {
	for i := range db.Content.Root.Groups {
		if &db.Content.Root.Groups[i] == g {
			db.Content.Root.Groups = append(db.Content.Root.Groups[:i], db.Content.Root.Groups[i+1:]...)
			return true
		}
	}
	return false
}

// applyEntryAttachments retains existing binary references and stages all changes
// on the cloned database that will be committed with the rest of the entry.
func applyEntryAttachments(db *gok.Database, entry *gok.Entry, attachments []AttachmentEdit) error {
	if attachments == nil {
		return nil
	}
	original := entry.Binaries
	// Validate every source before adding any new binary to the candidate database.
	for _, attachment := range attachments {
		if attachment.OriginalIndex != nil {
			index := *attachment.OriginalIndex
			if index < 0 || index >= len(original) || original[index].Name != attachment.OriginalName {
				return ErrUnsupported
			}
		}
	}
	desired := make([]gok.BinaryReference, 0, len(attachments))
	for _, attachment := range attachments {
		if attachment.OriginalIndex != nil {
			ref := original[*attachment.OriginalIndex]
			ref.Name = attachment.Name
			desired = append(desired, ref)
		} else {
			bin := db.AddBinary(attachment.Data)
			desired = append(desired, bin.CreateReference(attachment.Name))
		}
	}
	entry.Binaries = desired
	return nil
}

func selectedAttachmentIndex(e *gok.Entry, change Change) (int, error) {
	if change.AttachmentIndex != nil {
		i := *change.AttachmentIndex
		if i < 0 || i >= len(e.Binaries) || e.Binaries[i].Name != change.AttachmentName {
			return 0, ErrUnsupported
		}
		return i, nil
	}
	found := -1
	for i := range e.Binaries {
		if e.Binaries[i].Name != change.AttachmentName {
			continue
		}
		if found >= 0 {
			return 0, ErrAmbiguousAttachment
		}
		found = i
	}
	if found < 0 {
		return 0, ErrUnsupported
	}
	return found, nil
}
func countNativeGroup(id string, db *Database, entries, groups *int) {
	for _, g := range db.Groups {
		if g.ParentUUID == id {
			*groups++
			countNativeGroup(g.UUID, db, entries, groups)
		}
	}
	for _, e := range db.Entries {
		if e.GroupUUID == id {
			*entries++
		}
	}
}

// AttachmentSizes reports the decoded size of each attachment in reference
// order, including duplicate names. Missing or malformed binaries are unknown.
func (b *NativeBackend) AttachmentSizes(ctx context.Context, db *Database, _ Credentials, entryID string) ([]int64, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrUnlock
	}
	_, entry := findNativeEntry(s.db, entryID)
	if entry == nil {
		return nil, ErrUnsupported
	}
	sizes := make([]int64, len(entry.Binaries))
	binarySizes := make(map[int]int64)
	var scanned int64
	for i, ref := range entry.Binaries {
		if err := contextError(ctx); err != nil {
			return nil, err
		}
		sizes[i] = -1
		bin := ref.Find(s.db)
		if bin == nil {
			continue
		}
		if size, cached := binarySizes[bin.ID]; cached {
			sizes[i] = size
			continue
		}
		size, valid := nativeBinarySize(s.db, bin)
		if valid {
			scanned += size
			if scanned > maxBinarySizeScanBytes {
				return nil, fmt.Errorf("%w: attachment size scan limit exceeded", ErrUnsupported)
			}
			sizes[i] = size
		}
		binarySizes[bin.ID] = sizes[i]
	}
	return sizes, nil
}

func (b *NativeBackend) ExportAttachment(ctx context.Context, db *Database, _ Credentials, entryID, name string) ([]byte, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrUnlock
	}
	_, e := findNativeEntry(s.db, entryID)
	if e == nil {
		return nil, ErrUnsupported
	}
	index, err := selectedAttachmentIndex(e, Change{AttachmentName: name})
	if err != nil {
		return nil, err
	}
	ref := &e.Binaries[index]
	bin := ref.Find(s.db)
	if bin == nil {
		return nil, ErrMalformed
	}
	var data []byte
	if s.db.Header != nil && s.db.Header.IsKdbx4() {
		// KDBX 4 stores raw attachment bytes, which can resemble Base64.
		data = bin.Content
	} else {
		data, err = bin.GetContentBytes()
		if err != nil {
			return nil, err
		}
	}
	// Callers own and wipe the result; never expose the database backing slice.
	return append([]byte(nil), data...), nil
}

func (b *NativeBackend) InfoDatabase(ctx context.Context, db *Database) (DatabaseInfo, error) {
	if err := contextError(ctx); err != nil {
		return DatabaseInfo{}, err
	}
	if db == nil || db.native == nil {
		return DatabaseInfo{}, ErrUnlock
	}
	info := DatabaseInfo{Name: db.Name, UUID: db.RootUUID, RecycleBinEnabled: db.RecycleBinEnabled, GroupCount: len(db.Groups), EntryCount: len(db.Entries)}
	state := db.native
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.db != nil && state.db.Header != nil && state.db.Header.FileHeaders != nil {
		header := state.db.Header.FileHeaders
		info.Cipher = hex.EncodeToString(header.CipherID)
		if state.db.Header.IsKdbx4() && header.KdfParameters != nil {
			info.KDF = hex.EncodeToString(header.KdfParameters.UUID)
		} else {
			info.KDF = "AES-KDF"
		}
	}
	now := time.Now()
	for _, e := range db.Entries {
		if e.ExpiryEnabled && !e.Expires.IsZero() && e.Expires.Before(now) {
			info.ExpiredEntryCount++
		}
	}
	return info, nil
}

func (b *NativeBackend) ChangeCredentials(ctx context.Context, db *Database, _ Credentials, newCreds Credentials, backupDir string) (*Database, error) {
	return b.ChangeCredentialsAllowingMetadataLoss(ctx, db, newCreds, backupDir, [32]byte{})
}

// ChangeCredentialsAllowingMetadataLoss retries credential rotation only when
// the caller has obtained consent for this open database revision.
func (b *NativeBackend) ChangeCredentialsAllowingMetadataLoss(ctx context.Context, db *Database, newCreds Credentials, backupDir string, consent [32]byte) (*Database, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if db == nil || db.native == nil {
		return nil, ErrUnlock
	}
	if newCreds.YubiKey != "" {
		return nil, ErrUnsupported
	}
	if err := validateNewCredentials(newCreds); err != nil {
		return nil, err
	}
	s := db.native
	s.mu.Lock()
	defer s.mu.Unlock()
	releasePath := lockNativePath(s.path)
	defer releasePath()
	if s.writeBlocked {
		expected := credentialLossOperation(s.path, db.Revision)
		if subtle.ConstantTimeCompare(consent[:], expected[:]) != 1 {
			return nil, &DataLossError{Fields: append([]string(nil), s.lossFields...), Path: s.path, Revision: db.Revision, Operation: expected}
		}
	}
	revision, err := Revision(s.path)
	if err != nil {
		return nil, ErrInvalidPath
	}
	if revision != db.Revision {
		return nil, ErrExternalChanged
	}
	if err := backupVault(s.path, backupDir); err != nil {
		return nil, ErrBackup
	}
	originalDB := s.db
	candidate, err := cloneNativeDatabase(originalDB)
	if err != nil {
		return nil, err
	}
	next, err := nativeCredentials(newCreds)
	if err != nil {
		scrubNativeDatabase(candidate)
		return nil, ErrUnlock
	}
	candidate.Credentials = next
	candidate.Content.Meta.MasterKeyChanged = nativeTimestamp()
	revision, err = Revision(s.path)
	if err != nil || revision != db.Revision {
		scrubNativeDatabase(candidate)
		return nil, ErrExternalChanged
	}
	if err := contextError(ctx); err != nil {
		scrubNativeDatabase(candidate)
		return nil, err
	}
	info, err := os.Stat(s.path)
	if err != nil || !info.Mode().IsRegular() {
		scrubNativeDatabase(candidate)
		return nil, ErrInvalidPath
	}
	if err := validateNativeUUIDs(candidate); err != nil {
		scrubNativeDatabase(candidate)
		return nil, err
	}
	saved, err := writeNativeFile(ctx, s.path, candidate, info.Mode(), db.Revision)
	if err != nil {
		scrubNativeDatabase(candidate)
		return nil, err
	}
	s.db = candidate
	s.writeBlocked = false
	s.lossFields = nil
	s.protectedLocked = true
	scrubNativeDatabase(originalDB)
	fresh, err := b.modelUnderLock(db)
	if err != nil {
		return nil, err
	}
	fresh.Path = s.path
	fresh.Revision = saved
	fresh.nativeOwner = db.nativeOwner
	db.nativeOwner = false
	return fresh, nil
}

func (b *NativeBackend) TOTP(ctx context.Context, db *Database, _ Credentials, entryID string) (TOTPResult, error) {
	if err := contextError(ctx); err != nil {
		return TOTPResult{}, err
	}
	fields, err := b.EntryDetails(ctx, db, entryID)
	if err != nil {
		return TOTPResult{}, err
	}
	fieldValue, seedEncoding := "", "BASE32"
	period, digits, algorithm := 30, 6, "SHA1"
	for _, field := range fields {
		switch field.Name {
		case "Period", "TimeOtp-Period", "TimeOtp-Step", "KeePass2TimeOtp-Period", "KeePass2TimeOtp-Step":
			_, _ = fmt.Sscan(field.Value, &period)
		case "Digits", "TimeOtp-Digits", "KeePass2TimeOtp-Digits":
			_, _ = fmt.Sscan(field.Value, &digits)
		case "Algorithm", "TimeOtp-Algorithm", "KeePass2TimeOtp-Algorithm":
			algorithm = strings.ToUpper(field.Value)
		default:
			if isTOTPSeedField(field.Name) {
				if fieldValue == "" {
					fieldValue = field.Value
					if strings.HasSuffix(field.Name, "-Hex") {
						seedEncoding = "HEX"
					} else if strings.HasSuffix(field.Name, "-Base64") {
						seedEncoding = "BASE64"
					} else if strings.HasSuffix(field.Name, "-Utf8") {
						seedEncoding = "UTF8"
					}
				}
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(fieldValue), "otpauth://") {
		parsed, parseErr := url.Parse(fieldValue)
		if parseErr != nil || parsed.Host != "totp" {
			return TOTPResult{}, ErrUnsupported
		}
		query := parsed.Query()
		fieldValue = query.Get("secret")
		if query.Get("period") != "" {
			_, _ = fmt.Sscan(query.Get("period"), &period)
		}
		if query.Get("digits") != "" {
			_, _ = fmt.Sscan(query.Get("digits"), &digits)
		}
		if query.Get("algorithm") != "" {
			algorithm = strings.ToUpper(query.Get("algorithm"))
		}
	}
	if fieldValue == "" {
		return TOTPResult{}, ErrUnsupported
	}
	if period < 1 || period > 86400 || (digits != 6 && digits != 8) {
		return TOTPResult{}, ErrUnsupported
	}
	var seed []byte
	switch seedEncoding {
	case "HEX":
		seed, err = hex.DecodeString(strings.TrimSpace(fieldValue))
	case "BASE64":
		seed, err = base64.StdEncoding.DecodeString(strings.TrimSpace(fieldValue))
	case "UTF8":
		seed = []byte(fieldValue)
	default:
		seedText := strings.TrimRight(strings.ToUpper(strings.TrimSpace(fieldValue)), "=")
		seed, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(seedText)
	}
	if err != nil {
		return TOTPResult{}, ErrUnsupported
	}
	now := time.Now()
	counter := uint64(now.Unix() / int64(period))
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	hash := sha1.New
	switch algorithm {
	case "SHA1":
	case "SHA256":
		hash = sha256.New
	case "SHA512":
		hash = sha512.New
	default:
		return TOTPResult{}, ErrUnsupported
	}
	mac := hmac.New(hash, seed)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	divisor := uint32(1)
	for i := 0; i < digits; i++ {
		divisor *= 10
	}
	code := (binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff) % divisor
	return TOTPResult{Code: []byte(fmt.Sprintf("%0*d", digits, code)), PeriodSeconds: period, RemainingSeconds: period - int(now.Unix()%int64(period))}, nil
}

var _ Backend = (*NativeBackend)(nil)
var _ Writer = (*NativeBackend)(nil)
