package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	gok "github.com/tobischo/gokeepasslib/v3"
	"github.com/tobischo/gokeepasslib/v3/wrappers"
)

func TestNativeKDBX41FixturePreservesMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.kdbx")
	creds := Credentials{Password: []byte("synthetic 4.1 fixture")}
	defer creds.Clear()
	raw := gok.NewDatabase(gok.WithDatabaseKDBXVersion41())
	raw.Credentials, _ = nativeCredentials(creds)
	stamp := wrappers.Now()
	raw.Content.Meta.CustomIcons = []gok.CustomIcon{{UUID: gok.NewUUID(), Name: "Named custom icon", Data: "AQ==", LastModificationTime: &stamp}}
	raw.Content.Meta.CustomData = []gok.CustomData{{Key: "meta", Value: "value", LastModificationTime: &stamp}}
	group := &raw.Content.Root.Groups[0]
	group.Tags = "roottag1;roottag2"
	group.CustomData = []gok.CustomData{{Key: "group", Value: "group custom data"}}
	sub := gok.NewGroup()
	sub.Tags = "subgrouptag"
	parentUUID := group.UUID
	sub.PreviousParentGroup = &parentUUID
	entry := gok.NewEntry()
	setNativeValue(&entry, "Title", "Original", false)
	setNativeValue(&entry, "Password", "synthetic-entry-secret", true)
	entryUUID := uuidString(entry.UUID)
	quality := wrappers.NewBoolWrapper(false)
	entry.QualityCheck = &quality
	entry.PreviousParentGroup = &parentUUID
	sub.Entries = []gok.Entry{entry}
	group.Groups = []gok.Group{sub}
	if err := raw.LockProtectedEntries(); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeFileExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	backend := NewBackend()
	db, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Clear() }()
	if db.native.writeBlocked {
		t.Fatalf("supported 4.1 fields blocked: %v", db.native.lossFields)
	}
	check := func(db *Database) {
		t.Helper()
		raw := db.native.db
		if !raw.Header.IsKdbx41() {
			t.Fatal("file version changed")
		}
		meta := raw.Content.Meta
		if len(meta.CustomIcons) != 1 || meta.CustomIcons[0].Name != "Named custom icon" || meta.CustomIcons[0].LastModificationTime == nil || len(meta.CustomData) != 1 || meta.CustomData[0].LastModificationTime == nil {
			t.Fatal("custom metadata changed")
		}
		group := raw.Content.Root.Groups[0]
		if group.Tags != "roottag1;roottag2" || len(group.CustomData) != 1 || group.CustomData[0].Value != "group custom data" {
			t.Fatal("group metadata changed")
		}
		if len(group.Groups) < 1 {
			t.Fatal("subgroup missing")
		}
		sub := group.Groups[0]
		if sub.Tags != "subgrouptag" || sub.PreviousParentGroup == nil || !sub.PreviousParentGroup.Compare(group.UUID) || len(sub.Entries) == 0 {
			t.Fatal("subgroup metadata changed")
		}
		entry := sub.Entries[0]
		if entry.QualityCheck == nil || entry.QualityCheck.Bool || entry.PreviousParentGroup == nil || !entry.PreviousParentGroup.Compare(group.UUID) {
			t.Fatal("entry metadata changed")
		}
	}
	check(db)
	applyFixtureChange(t, backend, &db, creds, Change{Kind: EditEntry, EntryUUID: entryUUID, Values: map[string]string{"Title": "Edited"}}, t.TempDir())
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if reopened.native.writeBlocked {
		t.Fatalf("saved 4.1 fields blocked: %v", reopened.native.lossFields)
	}
	check(reopened)
	secret, err := backend.ResolveField(context.Background(), reopened, creds, entryUUID, "Password")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secret)
	if string(secret) != "synthetic-entry-secret" {
		t.Fatal("protected value changed after save")
	}
	t.Run("KeePassXC", func(t *testing.T) {
		cli, err := exec.LookPath("keepassxc-cli")
		if err != nil {
			t.Skip("optional KeePassXC interoperability check")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, cli, "ls", path)
		cmd.Stdin = bytes.NewReader(append(bytes.Clone(creds.Password), '\n'))
		if err := cmd.Run(); err != nil {
			t.Fatalf("KeePassXC could not read saved 4.1 vault: %v", err)
		}
	})
}

func TestNativeOpenKDFErrors(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	headerLen := len(db.native.db.Header.RawData)
	originalID := gok.KdfArgon2
	offset := bytes.Index(raw[:headerLen], originalID)
	if offset < 0 {
		t.Fatal("fixture KDF ID missing")
	}
	raw[offset] ^= 0x80
	hash := sha256.Sum256(raw[:headerLen])
	copy(raw[headerLen:headerLen+len(hash)], hash[:])
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Open(context.Background(), path, creds); !errors.Is(err, ErrUnsupportedKDF) {
		t.Fatalf("got %v, want unsupported KDF", err)
	}
}

func TestNativeOpensArgon2ID(t *testing.T) {
	_, creds, original, backend := nativeFixture(t)
	original.Clear()
	path := filepath.Join(t.TempDir(), "argon2id.kdbx")
	raw := gok.NewDatabase(gok.WithDatabaseKDBXVersion41())
	raw.Credentials, _ = nativeCredentials(creds)
	raw.Header.FileHeaders.KdfParameters.UUID = gok.KdfArgon2id
	if err := writeNativeFileExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	db, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Clear() }()
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "argon2id"}}, t.TempDir())
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if !bytes.Equal(reopened.native.db.Header.FileHeaders.KdfParameters.UUID, gok.KdfArgon2id) {
		t.Fatal("KDF changed")
	}
}
