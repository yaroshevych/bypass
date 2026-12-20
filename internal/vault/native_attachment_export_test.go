package vault

import (
	"bytes"
	"context"
	"testing"
)

func TestNativeKDBX4AttachmentExportPreservesBase64LookingBytes(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer db.Clear()
	backup := t.TempDir()
	data := []byte("YWJjZA==")
	applyFixtureChange(t, backend, &db, creds, Change{
		Kind:      AddEntry,
		GroupUUID: db.RootUUID,
		Values:    map[string]string{"Title": "Base64 looking attachment"},
		Attachments: []AttachmentEdit{{
			Name: "payload.txt",
			Data: data,
		}},
	}, backup)

	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	got, err := backend.ExportAttachment(context.Background(), reopened, creds, reopened.Entries[0].UUID, "payload.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(got)
	if !bytes.Equal(got, data) {
		t.Fatalf("attachment bytes changed: got %q, want %q", got, data)
	}
}
