package widget

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bypass/internal/vault"
)

type memoryClipboard struct{ value []byte }

func (m *memoryClipboard) Write(_ context.Context, value []byte) error {
	m.value = append(m.value[:0], value...)
	return nil
}
func (m *memoryClipboard) Read(context.Context) ([]byte, error) {
	return append([]byte(nil), m.value...), nil
}

func TestItemsSearchUsesOnlyProjectedFields(t *testing.T) {
	s := NewSession(&memoryClipboard{}, time.Minute, t.TempDir())
	s.db = &vault.Database{Entries: []vault.Entry{
		{UUID: "netflix", GroupPath: "Passwords/Personal", Fields: []vault.Field{{Name: "Title", Value: "Netflix"}}},
		{UUID: "amazon", GroupPath: "Passwords/Personal", Fields: []vault.Field{{Name: "Title", Value: "Amazon"}, {Name: "UserName", Value: "internetflix@example.com"}}},
		{UUID: "deleted", Recycled: true, Fields: []vault.Field{{Name: "Title", Value: "Netflix"}}},
	}}

	items, err := s.Items(context.Background(), "net")
	if err != nil {
		t.Fatalf("search should use the projected entry fields: %v", err)
	}
	if len(items) != 2 || items[0].ID != "netflix" || items[1].ID != "amazon" {
		t.Fatalf("ranked search results: %+v", items)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Items(canceled, "net"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search error = %v, want context.Canceled", err)
	}
}

func TestSessionVaultLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vault.kdbx")
	backend := vault.NewBackend()
	creds := vault.Credentials{Password: []byte("synthetic master")}
	db, err := backend.CreateWithOptions(ctx, path, creds, vault.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := backend.Apply(ctx, db, creds, vault.Change{Kind: vault.AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Example", "Tags": "Favorite", "URL": "", "Notes": "first\nsecond", "TOTP Seed": "JBSWY3DPEHPK3PXP"}, CustomFields: []vault.Field{{Name: "password", Value: "custom secret", Protected: true}}, PasswordChanged: true, Password: []byte("synthetic secret")}, filepath.Join(t.TempDir(), "backups"))
	db.Clear()
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
	driver := &memoryClipboard{}
	s := NewSession(driver, time.Minute, filepath.Join(t.TempDir(), "backups"))
	password := []byte("synthetic master")
	if err := s.Open(ctx, path, password); err != nil {
		t.Fatal(err)
	}
	for _, b := range password {
		if b != 0 {
			t.Fatal("password not cleared")
		}
	}
	items, err := s.Items(ctx, "Example")
	if err != nil || len(items) != 1 {
		t.Fatalf("search failed: %v, %v", items, err)
	}
	if _, err := s.Items(ctx, strings.Repeat("x", 4097)); err == nil {
		t.Fatal("accepted an oversized search")
	}
	fields, err := s.Fields(ctx, items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		if field.Protected && field.Value != "" {
			t.Fatal("protected value exposed")
		}
	}
	last := -1
	foundTOTP, foundPassword := false, false
	for _, field := range fields {
		if field.Name == "URL" || field.Name == "UserName" {
			t.Fatalf("empty field %s was displayed", field.Name)
		}
		if rank := fieldOrder(field.Name); rank < last {
			t.Fatal("fields are not in TUI order")
		} else {
			last = rank
		}
		if field.Name == "TOTP" {
			foundTOTP = field.Protected && field.Value == ""
		}
		if field.Name == "Password" {
			foundPassword = field.Protected && field.Value == ""
		}
	}
	if !foundTOTP {
		t.Fatal("generated TOTP field is missing or unmasked")
	}
	if !foundPassword {
		t.Fatal("nonempty password field is missing or unmasked")
	}
	// A custom field that differs only by case must remain addressable by its
	// exact name even when a standard field has the same alias.
	customRef, err := relativeFieldReference("", "Example", "password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Targets(ctx, []string{customRef}); err == nil {
		t.Fatal("accepted a custom field reference that collides with a standard alias")
	}
	passwordValue, _, err := s.Reveal(ctx, items[0].ID, "Password")
	if err != nil || string(passwordValue) != "synthetic secret" {
		t.Fatal("password reveal failed")
	}
	clear(passwordValue)
	code, remaining, err := s.Reveal(ctx, items[0].ID, "TOTP")
	if err != nil || len(code) != 6 || remaining < 1 {
		t.Fatal("TOTP reveal failed")
	}
	clear(code)
	seed, _, err := s.Reveal(ctx, items[0].ID, "TOTP Seed")
	if err != nil || string(seed) != "JBSWY3DPEHPK3PXP" {
		t.Fatal("protected custom field reveal failed")
	}
	clear(seed)
	if _, _, err := s.Reveal(ctx, items[0].ID, "Notes"); err == nil {
		t.Fatal("unprotected field was accepted for reveal")
	}
	if err := s.CopyReference(ctx, items[0].ID, "TOTP"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Targets(ctx, []string{string(driver.value)}); err != nil {
		t.Fatal("generated TOTP reference cannot be resolved")
	}
	if err := s.CopyValue(ctx, items[0].ID, "Password"); err != nil {
		t.Fatal(err)
	}
	if string(driver.value) != "synthetic secret" {
		t.Fatal("copy failed")
	}
	if err := s.CopyReference(ctx, items[0].ID, "Password"); err != nil {
		t.Fatal(err)
	}
	if len(driver.value) == 0 || string(driver.value[:9]) != "bypass://" {
		t.Fatal("reference copy failed")
	}
	targets, err := s.Targets(ctx, []string{string(driver.value)})
	if err != nil || len(targets) != 1 {
		t.Fatalf("target resolution failed: %v", err)
	}
	if err := s.CopyReference(ctx, items[0].ID, "password"); err == nil {
		t.Fatal("copied a custom field reference that collides with a standard alias")
	}
	// The actual resolver rejects a bare title duplicated in another group.
	s.db.Entries = append(s.db.Entries, vault.Entry{UUID: "duplicate", GroupPath: "Passwords/Work", Fields: []vault.Field{{Name: "Title", Value: "Example"}, {Name: "Password", Value: "other"}}})
	if err := s.CopyReference(ctx, items[0].ID, "Password"); err == nil {
		t.Fatal("copied an ambiguous cross-group reference")
	}
	s.db.Entries = s.db.Entries[:len(s.db.Entries)-1]
	resolved, err := s.ResolveApproved(ctx, targets)
	if err != nil {
		t.Fatal(err)
	}
	if string(resolved[targets[0].Reference]) != "synthetic secret" {
		t.Fatal("approval resolved the wrong value")
	}
	for _, value := range resolved {
		clear(value)
	}
	if err := s.Lock(ctx); err != nil {
		t.Fatal(err)
	}
	if len(driver.value) != 0 {
		t.Fatal("clipboard retained after lock")
	}
	if _, err := s.Items(ctx, ""); err == nil {
		t.Fatal("locked vault remained accessible")
	}
	if _, err := s.ResolveApproved(ctx, targets); err == nil {
		t.Fatal("approved a locked vault")
	}
}

func TestAddFavoritePersistsAndPreservesTags(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.kdbx")
	backend := vault.NewBackend()
	creds := vault.Credentials{Password: []byte("test master")}
	db, err := backend.CreateWithOptions(ctx, path, creds, vault.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := backend.Apply(ctx, db, creds, vault.Change{Kind: vault.AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Example", "Tags": "Work"}}, filepath.Join(dir, "seed-backups"))
	db.Clear()
	if err != nil {
		t.Fatal(err)
	}
	id := updated.Entries[0].UUID
	updated.Clear()
	s := NewSession(&memoryClipboard{}, time.Minute, filepath.Join(dir, "backups"))
	if err := s.Open(ctx, path, []byte("test master")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavorite(ctx, id, true, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavorite(ctx, id, true, nil); err != nil {
		t.Fatal(err)
	}
	items, err := s.Items(ctx, "")
	if err != nil || len(items) != 1 || !items[0].Favorite {
		t.Fatalf("favorites: %+v, %v", items, err)
	}
	if err := s.SetFavorite(ctx, id, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavorite(ctx, id, false, nil); err != nil {
		t.Fatal(err)
	}
	items, err = s.Items(ctx, "")
	if err != nil || len(items) != 0 {
		t.Fatalf("favorites after removal: %+v, %v", items, err)
	}
	if err := s.Lock(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavorite(ctx, id, true, nil); err == nil {
		t.Fatal("added favorite while locked")
	}
	reopened, err := backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if got := strings.Join(reopened.Entries[0].Tags, ","); got != "Work" {
		t.Fatalf("tags: %q", got)
	}
}

func TestSessionReloadsChangedVaultWithoutPassword(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vault.kdbx")
	backend := vault.NewBackend()
	creds := vault.Credentials{Password: []byte("synthetic master")}
	db, err := backend.CreateWithOptions(ctx, path, creds, vault.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Clear(); creds.Clear() }()
	session := NewSession(&memoryClipboard{}, time.Minute, filepath.Join(t.TempDir(), "backups"))
	if err := session.Open(ctx, path, []byte("synthetic master")); err != nil {
		t.Fatal(err)
	}
	defer session.Lock(ctx)
	if changed, err := session.ReloadIfChanged(ctx); err != nil || changed {
		t.Fatalf("unchanged: %v %v", changed, err)
	}
	if _, err := session.Items(ctx, "new entry"); err != nil {
		t.Fatal(err)
	}
	updated, err := backend.Apply(ctx, db, creds, vault.Change{Kind: vault.AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "new entry"}}, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	db = updated
	if changed, err := session.ReloadIfChanged(ctx); err != nil || !changed {
		t.Fatalf("reload: %v %v", changed, err)
	}
	items, err := session.Items(ctx, "new entry")
	if err != nil || len(items) != 1 {
		t.Fatalf("updated search: %v %v", items, err)
	}
	replacement := vault.Credentials{Password: []byte("synthetic new master")}
	defer replacement.Clear()
	updated, err = backend.ChangeCredentials(ctx, db, creds, replacement, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	db = updated
	if changed, err := session.ReloadIfChanged(ctx); err == nil || changed {
		t.Fatalf("changed credentials: %v %v", changed, err)
	}
}

func TestReloadDetectsAtomicReplacementWithSameSizeAndMtime(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.kdbx")
	replacementPath := filepath.Join(dir, "replacement.kdbx")
	backend := vault.NewBackend()
	creds := vault.Credentials{Password: []byte("synthetic master")}
	defer creds.Clear()
	db, err := backend.CreateWithOptions(ctx, path, creds, vault.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	session := NewSession(&memoryClipboard{}, time.Minute, filepath.Join(dir, "backups"))
	if err := session.Open(ctx, path, []byte("synthetic master")); err != nil {
		t.Fatal(err)
	}
	defer session.Lock(ctx)
	if changed, err := session.ReloadIfChanged(ctx); err != nil || changed {
		t.Fatalf("initial vault check: changed=%v, err=%v", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the signature to make the reload observable without depending
	// on independent encrypted fixtures having identical lengths.
	data[0] ^= 0xff
	if err := os.WriteFile(replacementPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacementPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacementPath, path); err != nil {
		t.Fatal(err)
	}
	if changed, err := session.ReloadIfChanged(ctx); err == nil || changed {
		t.Fatalf("expected a reload failure for the replacement: changed=%v, err=%v", changed, err)
	}
	if _, err := session.Items(ctx, "*"); err != nil {
		t.Fatalf("transient reload failure locked the session: %v", err)
	}
}

func TestReferenceRespectsNativeGroupNames(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vault.kdbx")
	backend := vault.NewBackend()
	creds := vault.Credentials{Password: []byte("synthetic master")}
	defer creds.Clear()
	db, err := backend.CreateWithOptions(ctx, path, creds, vault.CreateOptions{DecryptionTimeMS: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Clear() }()
	backup := filepath.Join(t.TempDir(), "backups")
	apply := func(change vault.Change) {
		t.Helper()
		next, err := backend.Apply(ctx, db, creds, change, backup)
		if err != nil {
			t.Fatal(err)
		}
		db.Clear()
		db = next
	}
	apply(vault.Change{Kind: vault.CreateGroup, GroupUUID: db.RootUUID, NewName: "Passwords"})
	var passwords string
	for _, g := range db.Groups {
		if g.Name == "Passwords" && g.ParentUUID == db.RootUUID {
			passwords = g.UUID
		}
	}
	if passwords == "" {
		t.Fatal("missing Passwords group")
	}
	apply(vault.Change{Kind: vault.CreateGroup, GroupUUID: passwords, NewName: "Work"})
	var work string
	for _, g := range db.Groups {
		if g.ParentUUID == passwords && g.Name == "Work" {
			work = g.UUID
		}
	}
	apply(vault.Change{Kind: vault.AddEntry, GroupUUID: work, Values: map[string]string{"Title": "Example"}, PasswordChanged: true, Password: []byte("synthetic")})
	id := db.Entries[0].UUID
	apply(vault.Change{Kind: vault.CreateGroup, GroupUUID: db.RootUUID, NewName: "A/B"})
	var slash string
	for _, g := range db.Groups {
		if g.ParentUUID == db.RootUUID && g.Name == "A/B" {
			slash = g.UUID
		}
	}
	apply(vault.Change{Kind: vault.AddEntry, GroupUUID: slash, Values: map[string]string{"Title": "Slash"}, PasswordChanged: true, Password: []byte("synthetic")})
	apply(vault.Change{Kind: vault.AddEntry, GroupUUID: work, Values: map[string]string{"Title": "Has Space"}, PasswordChanged: true, Password: []byte("synthetic")})
	driver := &memoryClipboard{}
	s := NewSession(driver, time.Minute, backup)
	if err := s.Open(ctx, path, []byte("synthetic master")); err != nil {
		t.Fatal(err)
	}
	defer s.Lock(ctx)
	targets, err := s.Targets(ctx, []string{"bypass://Passwords/Work/Example#Password"})
	if err != nil || len(targets) != 1 || targets[0].EntryID != id {
		t.Fatalf("nested reference: %v", err)
	}
	if _, err := s.Targets(ctx, []string{"bypass://Work/Example#Password"}); err == nil {
		t.Fatal("matched nonexistent group")
	}
	if _, err := s.Targets(ctx, []string{"bypass://A/B/Slash#Password"}); err == nil {
		t.Fatal("matched slash in a group name as nested groups")
	}
	if err := s.CopyReference(ctx, id, "Password"); err != nil {
		t.Fatal(err)
	}
	if string(driver.value) != "bypass://Passwords/Work/Example#Password" {
		t.Fatalf("copied reference: %s", driver.value)
	}
	var slashEntry string
	for _, e := range s.db.Entries {
		if e.Get("Title") == "Slash" {
			slashEntry = e.UUID
		}
	}
	if err := s.CopyReference(ctx, slashEntry, "Password"); err == nil {
		t.Fatal("copied unsupported group name")
	}
	var spacedEntry string
	for _, e := range s.db.Entries {
		if e.Get("Title") == "Has Space" {
			spacedEntry = e.UUID
		}
	}
	if err := s.CopyReference(ctx, spacedEntry, "Password"); err == nil {
		t.Fatal("copied unsupported entry name")
	}
	if string(driver.value) != "bypass://Passwords/Work/Example#Password" {
		t.Fatal("rejected reference changed the clipboard")
	}
}
