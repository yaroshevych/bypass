package vault

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	gok "github.com/tobischo/gokeepasslib/v3"
	wrappers "github.com/tobischo/gokeepasslib/v3/wrappers"
)

func TestPasswordKeyFileRoundTrip(t *testing.T) {
	backend := NewBackend()
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "m0.key")
	if err := os.WriteFile(keyPath, bytes.Repeat([]byte{0x5a}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	creds := Credentials{Password: []byte("m0 synthetic keyfile master"), KeyFile: keyPath}
	defer creds.Clear()
	wrongPassword := Credentials{Password: []byte("m0 wrong master"), KeyFile: keyPath}
	defer wrongPassword.Clear()
	missingKey := Credentials{Password: []byte("m0 synthetic keyfile master")}
	defer missingKey.Clear()

	for _, format := range []string{"KDBX4", "KDBX3"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "m0-keyfile.kdbx")
			backup := filepath.Join(t.TempDir(), "backups")
			if format == "KDBX4" {
				db, err := backend.CreateWithOptions(ctx, path, creds, CreateOptions{DecryptionTimeMS: 100})
				if err != nil {
					t.Fatal(err)
				}
				updated, err := backend.Apply(ctx, db, creds, Change{
					Kind: AddEntry, GroupUUID: db.RootUUID,
					Values:          map[string]string{"Title": "Keyfile entry"},
					PasswordChanged: true, Password: []byte("synthetic-keyfile-password"),
				}, backup)
				db.Clear()
				if err != nil {
					t.Fatal(err)
				}
				updated.Clear()
			} else {
				raw := mustNewDatabase(gok.WithDatabaseKDBXVersion3())
				var err error
				raw.Credentials, err = nativeCredentials(creds)
				if err != nil {
					t.Fatal(err)
				}
				raw.Content.Meta.DatabaseName = "m0-keyfile.kdbx"
				root := &raw.Content.Root.Groups[0]
				root.Name = "Passwords"
				entry := mustNewEntry()
				setNativeValue(&entry, "Title", "Keyfile entry", false)
				setNativeValue(&entry, "Password", "synthetic-keyfile-password", true)
				root.Entries = []gok.Entry{entry}
				if err := raw.LockProtectedEntries(); err != nil {
					t.Fatal(err)
				}
				if err := writeNativeFileExclusive(path, raw); err != nil {
					t.Fatal(err)
				}
				db, err := backend.Open(ctx, path, creds)
				if err != nil {
					t.Fatal(err)
				}
				updated, err := backend.Apply(ctx, db, creds, Change{
					Kind: EditEntry, EntryUUID: db.Entries[0].UUID,
					Values: map[string]string{"Title": "Keyfile entry edited"},
				}, backup)
				db.Clear()
				if err != nil {
					t.Fatal(err)
				}
				updated.Clear()
			}

			opened, err := backend.Open(ctx, path, creds)
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Clear()
			if len(opened.Entries) != 1 {
				t.Fatalf("entries = %d, want 1", len(opened.Entries))
			}
			entryID := opened.Entries[0].UUID
			title := "Keyfile entry"
			if format == "KDBX3" {
				title = "Keyfile entry edited"
			}
			if got := opened.Entries[0].Get("Title"); got != title {
				t.Fatalf("title = %q, want %q", got, title)
			}
			secret, err := backend.ResolveField(ctx, opened, creds, entryID, "Password")
			if err != nil {
				t.Fatal(err)
			}
			defer clear(secret)
			if string(secret) != "synthetic-keyfile-password" {
				t.Fatal("key-file protected password did not round trip")
			}
			if probe, err := backend.Open(ctx, path, wrongPassword); err == nil {
				probe.Clear()
				t.Fatal("wrong password opened password+key-file vault")
			}
			if probe, err := backend.Open(ctx, path, missingKey); err == nil {
				probe.Clear()
				t.Fatal("missing key file opened password+key-file vault")
			}
		})
	}
}

func TestEntryMetadataReferenceAndExpiryRoundTrip(t *testing.T) {
	backend := NewBackend()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m0-metadata.kdbx")
	creds := Credentials{Password: []byte("m0 metadata master")}
	defer creds.Clear()

	raw := mustNewDatabase(gok.WithDatabaseKDBXVersion41())
	var err error
	raw.Credentials, err = nativeCredentials(creds)
	if err != nil {
		t.Fatal(err)
	}
	raw.Content.Meta.DatabaseName = "m0-metadata.kdbx"
	icon := wrappers.Now()
	iconUUID := mustNewUUID()
	raw.Content.Meta.CustomIcons = []gok.CustomIcon{{
		UUID: iconUUID, Name: "M0 icon", Data: "AQ==", LastModificationTime: &icon,
	}}
	root := &raw.Content.Root.Groups[0]
	root.Name = "Passwords"
	root.Tags = "root-tag"
	entry := mustNewEntry()
	entry.UUID = mustNewUUID()
	entry.IconID = 42
	entry.CustomIconUUID = iconUUID
	entry.ForegroundColor = "FF0000"
	entry.BackgroundColor = "00FF00"
	entry.OverrideURL = "cmd://example"
	entry.Tags = "alpha,beta"
	expiry := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	entry.Times.ExpiryTime = &wrappers.TimeWrapper{Time: expiry}
	entry.Times.Expires = wrappers.NewBoolWrapper(true)
	setNativeValue(&entry, "Title", "Reference Entry", false)
	setNativeValue(&entry, "Password", "{REF:P@I:00000000000000000000000000000000}", true)
	setNativeValue(&entry, "Notes", "first line\nsecond line", false)
	entry.Values = append(entry.Values,
		gok.ValueData{Key: "Recovery", Value: gok.V{Content: "one-use-code", Protected: wrappers.NewBoolWrapper(true)}},
		gok.ValueData{Key: "Linked", Value: gok.V{Content: "visible value", Protected: wrappers.NewBoolWrapper(false)}},
	)
	entry.CustomData = []gok.CustomData{{Key: "m0-entry-meta", Value: "keep", LastModificationTime: &icon}}
	root.Entries = []gok.Entry{entry}
	originalUUID := uuidString(entry.UUID)
	if err := raw.LockProtectedEntries(); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeFileExclusive(path, raw); err != nil {
		t.Fatal(err)
	}

	db, err := backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Clear()
	if db.native.writeBlocked {
		t.Fatalf("supported metadata blocked write: %v", db.native.lossFields)
	}
	modelEntry := db.Entries[0]
	if modelEntry.UUID != originalUUID {
		t.Fatal("entry UUID changed on open")
	}
	if !modelEntry.ExpiryEnabled || !modelEntry.Expires.Equal(expiry) {
		t.Fatalf("expiry = enabled %v at %v, want enabled true at %v", modelEntry.ExpiryEnabled, modelEntry.Expires, expiry)
	}
	fields, err := backend.EntryDetails(ctx, db, originalUUID)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]Field, len(fields))
	for _, field := range fields {
		got[field.Name] = field
	}
	if got["Password"].Value != "{REF:P@I:00000000000000000000000000000000}" || !got["Password"].Protected {
		t.Fatalf("reference password field = %#v, want literal protected reference preserved", got["Password"])
	}
	if got["Recovery"].Value != "one-use-code" || !got["Recovery"].Protected || got["Linked"].Value != "visible value" || got["Linked"].Protected {
		t.Fatalf("custom field protection changed: %#v %#v", got["Recovery"], got["Linked"])
	}

	updated, err := backend.Apply(ctx, db, creds, Change{
		Kind: EditEntry, EntryUUID: originalUUID,
		Values: map[string]string{"Title": "Reference Entry Edited"},
	}, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatal(err)
	}
	db.Clear()
	db = updated
	defer db.Clear()

	reopened, err := backend.Open(ctx, path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if reopened.native.writeBlocked {
		t.Fatalf("saved 4.1 metadata became unsupported: %v", reopened.native.lossFields)
	}
	if len(reopened.Entries) != 1 || reopened.Entries[0].UUID != originalUUID || reopened.Entries[0].Get("Title") != "Reference Entry Edited" {
		t.Fatalf("edited entry did not round trip: %#v", reopened.Entries)
	}
	if !reopened.Entries[0].ExpiryEnabled || !reopened.Entries[0].Expires.Equal(expiry) {
		t.Fatal("expiry changed after edit")
	}
	reopenedFields, err := backend.EntryDetails(ctx, reopened, originalUUID)
	if err != nil {
		t.Fatal(err)
	}
	got = make(map[string]Field, len(reopenedFields))
	for _, field := range reopenedFields {
		got[field.Name] = field
	}
	if got["Password"].Value != "{REF:P@I:00000000000000000000000000000000}" || !got["Password"].Protected {
		t.Fatalf("reference field changed after edit: %#v", got["Password"])
	}
	if got["Notes"].Value != "first line\nsecond line" || got["Recovery"].Value != "one-use-code" || !got["Recovery"].Protected {
		t.Fatal("notes or custom field changed after edit")
	}
	rawEntry := reopened.native.db.Content.Root.Groups[0].Entries[0]
	if rawEntry.IconID != 42 || uuidString(rawEntry.CustomIconUUID) != uuidString(iconUUID) {
		t.Fatalf("entry icon metadata changed: ID %d icon %s", rawEntry.IconID, uuidString(rawEntry.CustomIconUUID))
	}
	if rawEntry.ForegroundColor != "FF0000" || rawEntry.BackgroundColor != "00FF00" || rawEntry.OverrideURL != "cmd://example" || rawEntry.Tags != "alpha,beta" {
		t.Fatalf("entry presentation metadata changed: %#v", rawEntry)
	}
	if len(rawEntry.CustomData) != 1 || rawEntry.CustomData[0].Key != "m0-entry-meta" || rawEntry.CustomData[0].Value != "keep" {
		t.Fatalf("entry custom data changed: %#v", rawEntry.CustomData)
	}
	if len(reopened.native.db.Content.Meta.CustomIcons) != 1 || reopened.native.db.Content.Meta.CustomIcons[0].Name != "M0 icon" {
		t.Fatal("custom icon metadata changed")
	}
}
