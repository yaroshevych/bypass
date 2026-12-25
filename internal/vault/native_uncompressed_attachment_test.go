package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	gok "github.com/tobischo/gokeepasslib/v3"
	w "github.com/tobischo/gokeepasslib/v3/wrappers"
	"path/filepath"
	"testing"
)

func TestNativeKDBX3UncompressedAttachmentRoundTrip(t *testing.T) {
	_, c, d, b := nativeFixture(t)
	d.Clear()
	p := filepath.Join(t.TempDir(), "v3.kdbx")
	raw := mustNewDatabase(gok.WithDatabaseKDBXVersion3())
	raw.Credentials, _ = nativeCredentials(c)
	raw.Content.Meta.Binaries = append(raw.Content.Meta.Binaries, gok.Binary{ID: 0, Content: []byte(base64.StdEncoding.EncodeToString([]byte("x"))), Compressed: w.NewBoolWrapper(false)})
	raw.Content.Root.Groups[0].Entries = nil
	e := mustNewEntry()
	setNativeValue(&e, "Title", "Files", false)
	e.Binaries = append(e.Binaries, raw.Content.Meta.Binaries[0].CreateReference("x"))
	raw.Content.Root.Groups[0].Entries = append(raw.Content.Root.Groups[0].Entries, e)
	if err := writeNativeFileExclusive(p, raw); err != nil {
		t.Fatal(err)
	}
	d, err := b.Open(context.Background(), p, c)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Clear()
	sizes, err := b.AttachmentSizes(context.Background(), d, c, d.Entries[0].UUID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sizes) != 1 || sizes[0] != 1 {
		t.Errorf("uncompressed attachment sizes: %v", sizes)
	}
	got, err := b.ExportAttachment(context.Background(), d, c, d.Entries[0].UUID, "x")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte("x")) {
		t.Errorf("uncompressed export got %x", got)
	}
	t.Run("KeePassXC", func(t *testing.T) { verifyKeePassXCAttachment(t, p, c.Password, "Files", "x", []byte("x")) })
}
