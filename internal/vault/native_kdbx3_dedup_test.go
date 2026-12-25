package vault

import (
	"bytes"
	"context"
	gok "github.com/tobischo/gokeepasslib/v3"
	"path/filepath"
	"testing"
)

func TestNativeKDBX3AttachmentCollisionRoundTrip(t *testing.T) {
	_, c, d, b := nativeFixture(t)
	d.Clear()
	p := filepath.Join(t.TempDir(), "v3.kdbx")
	raw := mustNewDatabase(gok.WithDatabaseKDBXVersion3())
	raw.Content.Root.Groups[0].Entries = nil
	raw.Credentials, _ = nativeCredentials(c)
	if err := writeNativeFileExclusive(p, raw); err != nil {
		t.Fatal(err)
	}
	var err error
	d, err = b.Open(context.Background(), p, c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { d.Clear() }()
	backup := t.TempDir()
	applyFixtureChange(t, b, &d, c, Change{Kind: AddEntry, GroupUUID: d.RootUUID, Values: map[string]string{"Title": "Files"}, Attachments: []AttachmentEdit{{Name: "first", Data: []byte("hello")}}}, backup)
	id := d.Entries[0].UUID
	_, e := findNativeEntry(d.native.db, id)
	input := bytes.Clone(e.Binaries[0].Find(d.native.db).Content)
	applyFixtureChange(t, b, &d, c, Change{Kind: AddAttachment, EntryUUID: id, AttachmentName: "second", AttachmentData: input}, backup)
	reopened, err := b.Open(context.Background(), p, c)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	got, err := b.ExportAttachment(context.Background(), reopened, c, id, "second")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, input) {
		t.Errorf("imported %d bytes, exported %d", len(input), len(got))
	}
	t.Run("KeePassXC", func(t *testing.T) {
		verifyKeePassXCAttachment(t, p, c.Password, "Files", "first", []byte("hello"))
		verifyKeePassXCAttachment(t, p, c.Password, "Files", "second", input)
	})
}
