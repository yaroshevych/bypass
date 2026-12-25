package vault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	gok "github.com/tobischo/gokeepasslib/v3"
	"github.com/tobischo/gokeepasslib/v3/wrappers"
)

func TestCustomDataModificationTimeSurvivesSave(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	stamp := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	wrappedStamp := wrappers.TimeWrapper{Time: stamp}
	db.native.db.Content.Meta.CustomData = []gok.CustomData{{Key: "plugin", Value: "value", LastModificationTime: &wrappedStamp}}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := gok.NewEncoder(f).Encode(db.native.db); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	db.Clear()
	db, err = backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Clear()
	if db.native.writeBlocked {
		t.Fatalf("supported metadata blocked write: %v", db.native.lossFields)
	}
	updated, err := backend.Apply(context.Background(), db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "test"}}, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	items := reopened.native.db.Content.Meta.CustomData
	if len(items) != 1 || items[0].Key != "plugin" || items[0].Value != "value" || items[0].LastModificationTime == nil || !items[0].LastModificationTime.Time.Equal(stamp) {
		t.Fatalf("custom metadata did not survive save: %#v", items)
	}
}

func TestDiscardedApplyResultPreservesLiveDatabase(t *testing.T) {
	_, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	snapshot := db.Clone()
	defer snapshot.Clear()

	updated, err := backend.Apply(context.Background(), snapshot, creds, Change{
		Kind: AddEntry, GroupUUID: snapshot.RootUUID,
		Values: map[string]string{"Title": "Committed entry"},
	}, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	entryID := updated.Entries[0].UUID

	// A session may reject a completed result after another UI operation wins.
	// Results from borrowed snapshots must remain non-owning, so clearing one
	// cannot tear down the live database's native state.
	updated.Clear()
	if !db.Unlocked() {
		t.Fatal("discarding the result cleared the live database")
	}
	fields, err := backend.EntryDetails(context.Background(), db, entryID)
	if err != nil {
		t.Fatalf("live database stopped working after result discard: %v", err)
	}
	if len(fields) == 0 {
		t.Fatal("live database returned no entry details after result discard")
	}
}

func TestDiscardedCredentialChangeResultPreservesLiveDatabase(t *testing.T) {
	_, creds, db, backend := nativeFixture(t)
	t.Cleanup(func() { db.Clear() })
	applyFixtureChange(t, backend, &db, creds, Change{
		Kind: AddEntry, GroupUUID: db.RootUUID,
		Values: map[string]string{"Title": "Credential entry"},
	}, filepath.Join(t.TempDir(), "backups"))

	snapshot := db.Clone()
	defer snapshot.Clear()
	nextCredentials := Credentials{Password: []byte("replacement native fixture master")}
	defer nextCredentials.Clear()
	updated, err := backend.ChangeCredentials(context.Background(), snapshot, creds, nextCredentials, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatalf("change credentials from borrowed snapshot: %v", err)
	}
	entryID := updated.Entries[0].UUID
	updated.Clear()
	if _, err := backend.EntryDetails(context.Background(), db, entryID); err != nil {
		t.Fatalf("discarding credential-change result cleared the live database: %v", err)
	}
}

func TestNativeModelInheritsGroupSearchSetting(t *testing.T) {
	db := mustNewDatabase()
	root := mustNewGroup()
	root.Name = "Root"
	root.EnableSearching = wrappers.NullableBoolWrapper{}
	inherited := mustNewGroup()
	inherited.Name = "Inherited"
	inherited.EnableSearching = wrappers.NullableBoolWrapper{}
	disabled := mustNewGroup()
	disabled.Name = "Disabled"
	disabled.EnableSearching = wrappers.NewNullableBoolWrapper(false)
	child := mustNewGroup()
	child.Name = "Disabled child"
	child.EnableSearching = wrappers.NullableBoolWrapper{}
	enabled := mustNewGroup()
	enabled.Name = "Re-enabled"
	enabled.EnableSearching = wrappers.NewNullableBoolWrapper(true)
	disabled.Groups = []gok.Group{child, enabled}
	root.Groups = []gok.Group{inherited, disabled}
	db.Content.Root.Groups = []gok.Group{root}
	model, err := nativeModel(&nativeState{db: db})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"Root": true, "Inherited": true, "Disabled": false, "Disabled child": false, "Re-enabled": true}
	for _, group := range model.Groups {
		if group.SearchEnabled != want[group.Name] {
			t.Errorf("group %q search = %v, want %v", group.Name, group.SearchEnabled, want[group.Name])
		}
	}
}

func TestOpenRejectsDuplicateLiveUUIDsWithoutChangingVault(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*gok.Group)
	}{
		{"entries", func(root *gok.Group) {
			duplicate := root.Entries[0]
			root.Entries = append(root.Entries, duplicate)
		}},
		{"nested groups", func(root *gok.Group) {
			duplicate := mustNewGroup()
			duplicate.UUID = root.UUID
			duplicate.Name = "Nested duplicate"
			root.Groups = append(root.Groups, duplicate)
		}},
		{"entry and group", func(root *gok.Group) {
			root.Entries[0].UUID = root.Groups[0].UUID
		}},
		{"zero entry", func(root *gok.Group) {
			root.Entries[0].UUID = gok.UUID{}
		}},
		{"zero group", func(root *gok.Group) {
			root.Groups[0].UUID = gok.UUID{}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, creds, db, backend := nativeFixture(t)
			root := &db.native.db.Content.Root.Groups[0]
			root.Entries = []gok.Entry{mustNewEntry()}
			root.Groups = []gok.Group{mustNewGroup()}
			tt.mutate(root)
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := gok.NewEncoder(file).Encode(db.native.db); err != nil {
				_ = file.Close()
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := backend.Open(context.Background(), path, creds); !errors.Is(err, ErrMalformed) {
				t.Fatalf("Open error = %v, want malformed vault", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("rejected vault was changed")
			}
		})
	}
}

func TestNativeOpenRejectsInvalidSignature(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-signature.kdbx")
	creds := Credentials{Password: []byte("synthetic invalid signature master")}
	defer creds.Clear()
	raw, err := gok.NewDatabase(gok.WithDatabaseKDBXVersion4())
	if err != nil {
		t.Fatal(err)
	}
	raw.Credentials, err = nativeCredentials(creds)
	if err != nil {
		t.Fatal(err)
	}
	raw.Header.Signature.BaseSignature[0] ^= 0xff
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := gok.NewEncoder(file).Encode(raw); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBackend().Open(context.Background(), path, creds); !errors.Is(err, ErrMalformed) {
		t.Fatalf("Open error = %v, want malformed vault", err)
	}
}

func TestNativeWritesRejectDuplicateLiveUUIDs(t *testing.T) {
	for _, write := range []struct {
		name string
		run  func(*NativeBackend, *Database, Credentials, string) error
	}{
		{"apply", func(backend *NativeBackend, db *Database, creds Credentials, backup string) error {
			_, err := backend.Apply(context.Background(), db, creds, Change{
				Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "blocked"},
			}, backup)
			return err
		}},
		{"change credentials", func(backend *NativeBackend, db *Database, creds Credentials, backup string) error {
			next := Credentials{Password: []byte("replacement master")}
			defer next.Clear()
			_, err := backend.ChangeCredentials(context.Background(), db, creds, next, backup)
			return err
		}},
	} {
		t.Run(write.name, func(t *testing.T) {
			path, creds, db, backend := nativeFixture(t)
			root := &db.native.db.Content.Root.Groups[0]
			duplicate := mustNewEntry()
			root.Entries = append(root.Entries, duplicate, duplicate)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := write.run(backend, db, creds, filepath.Join(t.TempDir(), "backups")); !errors.Is(err, ErrMalformed) {
				t.Fatalf("write error = %v, want malformed vault", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("rejected write changed the vault")
			}
		})
	}
}

func TestMemoryProtectionAppliesToNewStandardFields(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	protection := &db.native.db.Content.Meta.MemoryProtection
	protection.ProtectTitle.Bool = true
	protection.ProtectUserName.Bool = true
	protection.ProtectURL.Bool = true
	protection.ProtectNotes.Bool = true
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{
		Kind: AddEntry, GroupUUID: db.RootUUID,
		Values: map[string]string{
			"Title": "Protected Entry", "UserName": "protected-user",
			"URL": "https://example.test", "Notes": "protected-note",
			"Email": "plain@example.test",
		},
	}, backup)

	check := func(t *testing.T, raw *gok.Database) {
		t.Helper()
		entries := raw.Content.Root.Groups[0].Entries
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		got := make(map[string]bool)
		for _, value := range entries[0].Values {
			got[value.Key] = value.Value.Protected.Bool
		}
		for _, key := range []string{"Title", "UserName", "URL", "Notes"} {
			if !got[key] {
				t.Fatalf("%s protection = false, want true", key)
			}
		}
		if got["Email"] {
			t.Fatal("Email protection = true, want false")
		}
	}
	check(t, db.native.db)
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	check(t, opened.native.db)
}

func TestNativeUUIDValidationAllowsHistoryUUIDReuse(t *testing.T) {
	db := mustNewDatabase()
	entry := mustNewEntry()
	db.Content.Root.Groups[0].Entries = []gok.Entry{entry}
	historyEntry := entry
	db.Content.Root.Groups[0].Entries[0].Histories = []gok.History{{Entries: []gok.Entry{historyEntry}}}
	if err := validateNativeUUIDs(db); err != nil {
		t.Fatalf("history reuse rejected: %v", err)
	}
}

type cancelAfterFirstCheck struct {
	context.Context
	calls int
}

func (c *cancelAfterFirstCheck) Err() error {
	c.calls++
	if c.calls > 1 {
		return context.Canceled
	}
	return nil
}

func TestNativeBackendProtectedValueRoundTrip(t *testing.T) {
	backend := NewBackend()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vault.kdbx")
	creds := Credentials{Password: []byte("native-test-master")}
	db, err := backend.CreateWithOptions(ctx, path, creds, CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	entryPassword := []byte("synthetic UI entry password")
	updated, err := backend.Apply(ctx, db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Round trip", "Tags": "test"}, PasswordChanged: true, Password: entryPassword}, filepath.Join(t.TempDir(), "backups"))
	db.Clear()
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
	db, err = backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Clear()
	if len(db.Entries) != 1 || db.Entries[0].Get("Title") != "Round trip" {
		t.Fatalf("entries = %#v", db.Entries)
	}
	got, err := backend.ResolveField(ctx, db, Credentials{}, db.Entries[0].UUID, "Password")
	if err != nil {
		t.Fatal(err)
	}
	defer zero(got)
	if string(got) != string(entryPassword) {
		t.Fatalf("resolved protected field = %q, want test value", got)
	}
	if !containsString(db.Entries[0].Tags, "test") {
		t.Fatalf("tags = %v", db.Entries[0].Tags)
	}
	updated, err = backend.Apply(ctx, db, creds, Change{Kind: EditEntry, EntryUUID: db.Entries[0].UUID, Values: map[string]string{"Notes": "new"}}, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
	db.Clear()
	db, err = backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Clear()
	if len(db.Entries) != 1 || db.Entries[0].HistoryCount != 1 || len(db.Entries[0].History) != 1 {
		t.Fatalf("history summary=%#v", db.Entries)
	}
}

func TestUnsupportedMetadataConsentBacksUpBeforeLossyWrite(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	fields := unsupportedXMLFields([]byte(`<KeePassFile><Root><Group><UnknownPluginData>value</UnknownPluginData></Group></Root></KeePassFile>`), false)
	if len(fields) != 1 || fields[0] != "unsupported XML path: KeePassFile/Root/Group/UnknownPluginData" {
		t.Fatalf("unsupported metadata summary = %v", fields)
	}
	// Bind this detected loss to the disposable vault state.
	db.native.lossFields, db.native.writeBlocked = fields, true
	change := Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Consent"}, CustomFields: []Field{{Name: "Plugin", Value: "value", Protected: true}}}
	backups := filepath.Join(t.TempDir(), "backups")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.Apply(context.Background(), db, creds, change, backups)
	var loss *DataLossError
	if !errors.As(err, &loss) {
		t.Fatal("lossy write proceeded without consent")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("unconfirmed write changed the vault")
	}
	if entries, _ := os.ReadDir(backups); len(entries) != 0 {
		t.Fatal("unconfirmed write created a backup")
	}

	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	change.AllowDataLoss = true
	change.DataLossConsent = loss.Operation
	differentOperation := change
	differentOperation.Values = map[string]string{"Title": "Different mutation"}
	if _, err = backend.Apply(context.Background(), db, creds, differentOperation, backups); !errors.As(err, &loss) {
		t.Fatal("consent was reused for a different operation")
	}
	if _, err = backend.Apply(context.Background(), db, creds, change, blocker); !errors.Is(err, ErrBackup) {
		t.Fatalf("backup failure = %v", err)
	}
	after, err = os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("backup failure changed the vault")
	}

	updated, err := backend.Apply(context.Background(), db, creds, change, backups)
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	defer updated.Clear()
	if updated.native.writeBlocked || len(updated.native.lossFields) != 0 {
		t.Fatal("accepted save left stale metadata consent on the live database")
	}
	backupsFound, err := filepath.Glob(filepath.Join(backups, "*.kdbx"))
	if err != nil || len(backupsFound) != 1 {
		t.Fatalf("encrypted backup missing: %v %v", backupsFound, err)
	}
	backup, err := backend.Open(context.Background(), backupsFound[0], creds)
	if err != nil {
		t.Fatal("backup cannot be opened with original credentials")
	}
	defer backup.Clear()
	backupBytes, err := os.ReadFile(backupsFound[0])
	if err != nil || !bytes.Equal(before, backupBytes) {
		t.Fatal("encrypted backup did not preserve the exact original vault")
	}
}

func TestUnsupportedXMLFieldsAreContextAware(t *testing.T) {
	tests := []struct {
		name string
		xml  string
		want string
	}{
		{
			name: "unknown group field",
			xml:  `<KeePassFile><Root><Group><PluginField>x</PluginField></Group></Root></KeePassFile>`,
			want: "unsupported XML path: KeePassFile/Root/Group/PluginField",
		},
		{
			name: "name in wrong context",
			xml:  `<KeePassFile><Meta><CustomIcons><Icon><UnexpectedName>x</UnexpectedName></Icon></CustomIcons></Meta><Root/></KeePassFile>`,
			want: "unsupported XML path: KeePassFile/Meta/CustomIcons/Icon/UnexpectedName",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := unsupportedXMLFields([]byte(test.xml), false)
			if !containsString(fields, test.want) {
				t.Fatalf("unsupported fields = %v, want %q", fields, test.want)
			}
		})
	}

	valid := []byte(`<KeePassFile><Meta><CustomData><Item><Key>plugin</Key><Value>value</Value></Item></CustomData></Meta><Root><Group><Entry><Tags>entry-tag</Tags><Binary><Key>document.pdf</Key><Value Ref="0"/></Binary><History><Entry><Binary><Key>old.pdf</Key><Value Ref="1"/></Binary></Entry></History></Entry></Group></Root></KeePassFile>`)
	if fields := unsupportedXMLFields(valid, false); len(fields) != 0 {
		t.Fatalf("supported fields reported as unsupported: %v", fields)
	}
}

func TestNativeApplyCancellationKeepsLiveAndPersistedDatabaseUnchanged(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	revision := db.Revision
	ctx := &cancelAfterFirstCheck{Context: context.Background()}
	_, err = backend.Apply(ctx, db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "must roll back"}}, filepath.Join(t.TempDir(), "backups"))
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("canceled apply error = %v", err)
	}
	if len(db.Entries) != 0 || db.Revision != revision {
		t.Fatalf("live database changed after canceled apply: entries=%d revision changed=%t", len(db.Entries), db.Revision != revision)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("canceled apply changed the persisted database")
	}
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	if len(opened.Entries) != 0 {
		t.Fatal("canceled entry was persisted")
	}
}

func TestNativeBackendUsesUUIDsForDuplicateNames(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: CreateGroup, GroupUUID: db.RootUUID, NewName: "Same"}, backup)
	var firstGroup string
	for _, group := range db.Groups {
		if group.Name == "Same" {
			firstGroup = group.UUID
		}
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: CreateGroup, GroupUUID: db.RootUUID, NewName: "Same"}, backup)
	var groups []string
	for _, group := range db.Groups {
		if group.Name == "Same" {
			groups = append(groups, group.UUID)
		}
	}
	if len(groups) != 2 || groups[0] == groups[1] || firstGroup == "" {
		t.Fatal("duplicate group names did not retain distinct UUIDs")
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: groups[0], Values: map[string]string{"Title": "Duplicate"}}, backup)
	firstEntry := db.Entries[len(db.Entries)-1].UUID
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: groups[1], Values: map[string]string{"Title": "Duplicate"}}, backup)
	secondEntry := db.Entries[len(db.Entries)-1].UUID
	if firstEntry == secondEntry {
		t.Fatal("duplicate entry titles did not retain distinct UUIDs")
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: EditEntry, EntryUUID: firstEntry, Values: map[string]string{"Notes": "updated by UUID"}}, backup)
	for _, entry := range db.Entries {
		if entry.UUID == firstEntry && entry.Get("Notes") != "updated by UUID" {
			t.Fatal("the selected duplicate entry was not updated")
		}
		if entry.UUID == secondEntry && entry.Get("Notes") != "" {
			t.Fatal("editing one duplicate entry changed the other")
		}
	}
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	if len(opened.Entries) != 2 || opened.Entries[0].Get("Title") != "Duplicate" || opened.Entries[1].Get("Title") != "Duplicate" {
		t.Fatal("duplicate titles did not survive save and reopen")
	}
}

func TestNativeBackendAttachmentRoundTrip(t *testing.T) {
	_, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "With attachment"}}, backup)
	entryID := db.Entries[0].UUID
	data := []byte("synthetic attachment bytes\x00payload")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddAttachment, EntryUUID: entryID, AttachmentName: "sample.bin", AttachmentData: data}, backup)
	exported, err := backend.ExportAttachment(context.Background(), db, creds, entryID, "sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer zero(exported)
	if !bytes.Equal(exported, data) {
		t.Fatal("attachment bytes changed during save and export")
	}
	zero(exported)
	second, err := backend.ExportAttachment(context.Background(), db, creds, entryID, "sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer zero(second)
	if !bytes.Equal(second, data) {
		t.Fatal("clearing an exported attachment changed the stored attachment")
	}
}

func TestNativeAttachmentMutationRejectsAmbiguousNameAndSelectsOneReference(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Duplicate attachments"}}, backup)
	_, entry := findNativeEntry(db.native.db, db.Entries[0].UUID)
	first := db.native.db.AddBinary([]byte("first payload"))
	second := db.native.db.AddBinary([]byte("second payload"))
	entry.Binaries = append(entry.Binaries, first.CreateReference("same.bin"), second.CreateReference("same.bin"))
	db.Entries[0].AttachmentNames = []string{"same.bin", "same.bin"}
	if _, err := backend.ExportAttachment(context.Background(), db, creds, db.Entries[0].UUID, "same.bin"); !errors.Is(err, ErrAmbiguousAttachment) {
		t.Fatalf("ambiguous export error = %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = backend.Apply(context.Background(), db, creds, Change{Kind: RemoveAttachment, EntryUUID: db.Entries[0].UUID, AttachmentName: "same.bin"}, backup)
	if !errors.Is(err, ErrAmbiguousAttachment) {
		t.Fatalf("ambiguous remove error = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("ambiguous attachment rejection changed vault bytes")
	}
	if len(entry.Binaries) != 2 {
		t.Fatalf("ambiguous remove changed references: %d", len(entry.Binaries))
	}
	index := 1
	updated, err := backend.Apply(context.Background(), db, creds, Change{Kind: RemoveAttachment, EntryUUID: db.Entries[0].UUID, AttachmentName: "same.bin", AttachmentIndex: &index}, backup)
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	defer updated.Clear()
	_, entry = findNativeEntry(updated.native.db, updated.Entries[0].UUID)
	if len(entry.Binaries) != 1 || entry.Binaries[0].Value.ID != first.ID {
		t.Fatalf("selected removal left references = %#v", entry.Binaries)
	}
}

func TestNativeApplyPreservesExistingVaultPermissionsAndBackupBytes(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	if err := os.Chmod(path, 0754); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(t.TempDir(), "backups")
	updated, err := backend.Apply(context.Background(), db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Permission check"}}, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	defer updated.Clear()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0754 {
		t.Fatalf("replacement mode = %v, err %v", info.Mode().Perm(), err)
	}
	backups, err := filepath.Glob(filepath.Join(backupDir, "*.kdbx"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, err %v", backups, err)
	}
	backupBytes, err := os.ReadFile(backups[0])
	if err != nil || !bytes.Equal(before, backupBytes) {
		t.Fatal("backup did not preserve original encrypted bytes")
	}
}

func TestNativeBackendMoveEntryPersistsByUUID(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Move me"}, PasswordChanged: true, Password: []byte("move-secret")}, backup)
	entryID := db.Entries[0].UUID
	applyFixtureChange(t, backend, &db, creds, Change{Kind: CreateGroup, GroupUUID: db.RootUUID, NewName: "Archive"}, backup)
	var groupID string
	for _, group := range db.Groups {
		if group.Name == "Archive" {
			groupID = group.UUID
		}
	}
	if groupID == "" {
		t.Fatal("destination group missing")
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: MoveEntry, EntryUUID: entryID, GroupUUID: groupID}, backup)
	var moved *Entry
	for i := range db.Entries {
		if db.Entries[i].UUID == entryID {
			moved = &db.Entries[i]
		}
	}
	if moved == nil || moved.GroupUUID != groupID || moved.GroupPath != "/Archive/" {
		t.Fatalf("moved entry=%#v", moved)
	}
	got, err := backend.ResolveField(context.Background(), db, Credentials{}, entryID, "Password")
	if err != nil {
		t.Fatal(err)
	}
	defer zero(got)
	if string(got) != "move-secret" {
		t.Fatal("moving entry changed protected password")
	}
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	if len(opened.Entries) != 1 || opened.Entries[0].GroupUUID != groupID {
		t.Fatal("entry move did not survive reopen")
	}
}

func TestNativeBackendMoveEntryPreservesAttachmentAcrossRootGroups(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Move with attachment"}}, backup)
	entryID := db.Entries[0].UUID
	data := []byte("attachment stays with moved entry")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddAttachment, EntryUUID: entryID, AttachmentName: "kept.txt", AttachmentData: data}, backup)

	// KeePass permits multiple top-level groups. Add one directly to the fixture
	// to exercise the native library's binary cleanup during a cross-root move.
	destination := mustNewGroup()
	destination.Name = "Second root"
	destinationID := uuidString(destination.UUID)
	db.native.db.Content.Root.Groups = append(db.native.db.Content.Root.Groups, destination)
	db.Groups = append(db.Groups, Group{UUID: destinationID, Path: "/Second root/", Name: destination.Name, SearchEnabled: true})

	applyFixtureChange(t, backend, &db, creds, Change{Kind: MoveEntry, EntryUUID: entryID, GroupUUID: destinationID}, backup)
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Clear()
	exported, err := backend.ExportAttachment(context.Background(), opened, creds, entryID, "kept.txt")
	if err != nil {
		t.Fatalf("export attachment after moving across root groups: %v", err)
	}
	defer zero(exported)
	if !bytes.Equal(exported, data) {
		t.Fatalf("attachment after move = %q, want %q", exported, data)
	}
}

func TestNativeBackendTotpURLAndUnsupportedXMLDetection(t *testing.T) {
	backend := NewBackend()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "totp.kdbx")
	creds := Credentials{Password: []byte("totp-test-master")}
	db, err := backend.CreateWithOptions(ctx, path, creds, CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := backend.Apply(ctx, db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "TOTP", "otp": "otpauth://totp/Fixture?secret=JBSWY3DPEHPK3PXP&period=30&digits=6"}}, filepath.Join(t.TempDir(), "backups"))
	db.Clear()
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
	db, err = backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Clear()
	result, err := backend.TOTP(ctx, db, Credentials{}, db.Entries[0].UUID)
	if err != nil {
		t.Fatal(err)
	}
	defer zero(result.Code)
	if len(result.Code) != 6 || result.PeriodSeconds != 30 || result.RemainingSeconds < 1 || result.RemainingSeconds > 30 {
		t.Fatalf("TOTP result=%+v", result)
	}
	if !hasUnsupportedXML([]byte(`<?xml version="1.0"?><KeePassFile><Root><Group><UnknownPluginData>abc</UnknownPluginData></Group></Root></KeePassFile>`), false) {
		t.Fatal("unmodeled data must block writes")
	}
	if hasUnsupportedXML([]byte(`<?xml version="1.0"?><KeePassFile><Root><Group><Entry><String><Key>Title</Key><Value>x</Value></String></Entry></Group></Root></KeePassFile>`), false) {
		t.Fatal("modeled standard data was rejected")
	}
}

func TestEntryAttachmentEditsAreAtomic(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	backup := filepath.Join(t.TempDir(), "backups")
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Original"}}, backup)
	entryID := db.Entries[0].UUID
	for _, data := range [][]byte{[]byte("first"), []byte("second"), []byte("remove")} {
		name := "same.bin"
		if string(data) == "remove" {
			name = "remove.bin"
		}
		applyFixtureChange(t, backend, &db, creds, Change{Kind: AddAttachment, EntryUUID: entryID, AttachmentName: name, AttachmentData: data}, backup)
	}
	first, second := 0, 1
	changes := []AttachmentEdit{
		{Name: "renamed.bin", OriginalIndex: &second, OriginalName: "same.bin"},
		{Name: "same.bin", OriginalIndex: &first, OriginalName: "same.bin"},
		{Name: "added.bin", Data: []byte("new bytes")},
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: EditEntry, EntryUUID: entryID, Values: map[string]string{"Title": "Updated"}, Attachments: changes}, backup)
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	_, native := findNativeEntry(reopened.native.db, entryID)
	if native == nil || len(native.Binaries) != 3 {
		t.Fatal("attachment count did not round trip")
	}
	for i, want := range []struct{ name, data string }{{"renamed.bin", "second"}, {"same.bin", "first"}, {"added.bin", "new bytes"}} {
		ref := native.Binaries[i]
		if ref.Name != want.name {
			t.Fatalf("attachment %d has name %q", i, ref.Name)
		}
		bin := ref.Find(reopened.native.db)
		if bin == nil {
			t.Fatalf("attachment %d missing binary", i)
		}
		data, err := bin.GetContentBytes()
		if err != nil || string(data) != want.data {
			t.Fatalf("attachment %d content mismatch: %v", i, err)
		}
	}
	if reopened.Entries[0].Get("Title") != "Updated" {
		t.Fatal("field change was not committed with attachments")
	}
	sizes, err := backend.AttachmentSizes(context.Background(), reopened, creds, entryID)
	if err != nil || len(sizes) != 3 || sizes[0] != 6 || sizes[1] != 5 || sizes[2] != 9 {
		t.Fatalf("attachment sizes %v: %v", sizes, err)
	}
	// An invalid original reference cannot commit even the accompanying field edit.
	invalid := 9
	_, err = backend.Apply(context.Background(), db, creds, Change{Kind: EditEntry, EntryUUID: entryID, Values: map[string]string{"Title": "Must not save"}, Attachments: []AttachmentEdit{{Name: "bad.bin", OriginalIndex: &invalid, OriginalName: "bad.bin"}}}, backup)
	if err == nil {
		t.Fatal("invalid source reference was accepted")
	}
	again, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Clear()
	if again.Entries[0].Get("Title") != "Updated" {
		t.Fatal("invalid attachment change saved entry fields")
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: EditEntry, EntryUUID: entryID, Attachments: []AttachmentEdit{}}, backup)
	if len(db.Entries[0].AttachmentNames) != 0 {
		t.Fatal("empty list did not remove all attachments")
	}
}

func TestEntryAttachmentConsentBindsContents(t *testing.T) {
	change := Change{Kind: AddEntry, Attachments: []AttachmentEdit{{Name: "a", Data: []byte("one")}}}
	hash := changeLossOperation("vault", [32]byte{}, change)
	change.Attachments[0].Data = []byte("two")
	if hash == changeLossOperation("vault", [32]byte{}, change) {
		t.Fatal("consent did not bind attachment data")
	}
}

func TestCustomFieldConsentBindsFields(t *testing.T) {
	fields := func() []Field {
		return []Field{{Name: "A", Value: "one"}, {Name: "B", Value: "two", Protected: true}}
	}
	base := Change{Kind: AddEntry, CustomFields: fields()}
	hash := changeLossOperation("vault", [32]byte{}, base)
	if hash != changeLossOperation("vault", [32]byte{}, Change{Kind: AddEntry, CustomFields: fields()}) {
		t.Fatal("consent digest was not deterministic")
	}
	nilFields := Change{Kind: AddEntry}
	emptyFields := Change{Kind: AddEntry, CustomFields: []Field{}}
	if changeLossOperation("vault", [32]byte{}, nilFields) == changeLossOperation("vault", [32]byte{}, emptyFields) {
		t.Fatal("consent did not distinguish omitted from empty custom fields")
	}
	tests := []struct {
		name   string
		fields []Field
	}{
		{"name", []Field{{Name: "X", Value: "one"}, {Name: "B", Value: "two", Protected: true}}},
		{"value", []Field{{Name: "A", Value: "changed"}, {Name: "B", Value: "two", Protected: true}}},
		{"protection", []Field{{Name: "A", Value: "one"}, {Name: "B", Value: "two", Protected: false}}},
		{"count", []Field{{Name: "A", Value: "one"}}},
		{"order", []Field{{Name: "B", Value: "two", Protected: true}, {Name: "A", Value: "one"}}},
		{"nil", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changed := Change{Kind: AddEntry, CustomFields: tc.fields}
			if hash == changeLossOperation("vault", [32]byte{}, changed) {
				t.Fatal("consent did not bind custom fields")
			}
		})
	}
}

func TestNewEntryAttachmentsAndCancellation(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	backup := filepath.Join(t.TempDir(), "backups")
	change := Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "With files"}, Attachments: []AttachmentEdit{{Name: "first.bin", Data: []byte("one")}, {Name: "empty.bin", Data: []byte{}}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := backend.Apply(ctx, db, creds, change, backup); err == nil {
		t.Fatal("cancelled change succeeded")
	}
	if len(db.Entries) != 0 {
		t.Fatal("cancelled change modified the database")
	}
	applyFixtureChange(t, backend, &db, creds, change, backup)
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if len(reopened.Entries) != 1 || len(reopened.Entries[0].AttachmentNames) != 2 {
		t.Fatal("new entry attachments were not saved")
	}
	for _, tc := range []struct{ name, data string }{{"first.bin", "one"}, {"empty.bin", ""}} {
		data, err := backend.ExportAttachment(context.Background(), reopened, creds, reopened.Entries[0].UUID, tc.name)
		if err != nil || string(data) != tc.data {
			t.Fatalf("attachment %s did not round trip: %v", tc.name, err)
		}
		clear(data)
	}
}

func TestNativeRenameTagUpdatesLiveEntryAndPreservesHistory(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	backup := t.TempDir()
	apply := func(change Change) { applyFixtureChange(t, backend, &db, creds, change, backup) }
	apply(Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Before", "Tags": "old, keep"}})
	entryID := db.Entries[0].UUID
	apply(Change{Kind: EditEntry, EntryUUID: entryID, Values: map[string]string{"Title": "After"}})
	_, live := findNativeEntry(db.native.db, entryID)
	old := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	live.Times.LastModificationTime.Time = old
	apply(Change{Kind: RenameTag, TagName: "old", NewName: "new"})

	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	_, live = findNativeEntry(reopened.native.db, entryID)
	if live.Tags != "keep, new" {
		t.Fatal("live tag was not renamed")
	}
	if !reopened.Entries[0].Modified.After(old) {
		t.Fatal("tag rename did not update modification time")
	}
	if len(live.Histories) != 1 || len(live.Histories[0].Entries) != 1 {
		t.Fatal("entry history changed during tag rename")
	}
	if live.Histories[0].Entries[0].Tags != "old, keep" {
		t.Fatal("tag rename changed historical tags")
	}
}

func TestNativeRenameTagRejectsHistoryOnlyTag(t *testing.T) {
	_, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	backup := t.TempDir()
	apply := func(change Change) { applyFixtureChange(t, backend, &db, creds, change, backup) }
	apply(Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Before", "Tags": "old"}})
	entryID := db.Entries[0].UUID
	apply(Change{Kind: EditEntry, EntryUUID: entryID, Values: map[string]string{"Title": "After", "Tags": "new"}})
	_, err := backend.Apply(context.Background(), db, creds, Change{Kind: RenameTag, TagName: "old", NewName: "renamed"}, t.TempDir())
	if err != ErrUnsupported {
		t.Fatal("rename accepted a tag that exists only in entry history")
	}
}
