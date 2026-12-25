package vault

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	gok "github.com/tobischo/gokeepasslib/v3"
)

func TestNativeKDBX3LargeAttachmentRoundTrip(t *testing.T) {
	_, creds, original, backend := nativeFixture(t)
	original.Clear()
	path := filepath.Join(t.TempDir(), "large-v3.kdbx")
	raw := gok.NewDatabase(gok.WithDatabaseKDBXVersion3())
	raw.Content.Root.Groups[0].Entries = nil
	raw.Credentials, _ = nativeCredentials(creds)
	if err := writeNativeFileExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	db, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Clear() }()
	payload := make([]byte, 1200*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	applyFixtureChange(t, backend, &db, creds, Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Large"}, Attachments: []AttachmentEdit{{Name: "payload", Data: payload}}}, t.TempDir())
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// The high-entropy attachment remains larger than one content block after
	// compression and base64 encoding; duplicated blocks exceed this limit.
	if info.Size() < 1024*1024 || info.Size() > int64(len(payload)*2) {
		t.Fatalf("unexpected vault size %d for %d-byte attachment", info.Size(), len(payload))
	}
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	got, err := backend.ExportAttachment(context.Background(), reopened, creds, db.Entries[0].UUID, "payload")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("attachment changed after reopen")
	}
}
