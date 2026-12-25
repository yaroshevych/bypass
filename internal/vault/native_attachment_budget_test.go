package vault

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	gok "github.com/tobischo/gokeepasslib/v3"
	w "github.com/tobischo/gokeepasslib/v3/wrappers"
)

func compressedFixture(t *testing.T, binaryCount int, references int) (*Database, *NativeBackend, Credentials, string) {
	t.Helper()
	_, creds, db, backend := nativeFixture(t)
	db.Clear()

	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	zero := make([]byte, 1<<20)
	for range 64 {
		if _, err := zw.Write(zero); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "compressed.kdbx")
	raw := mustNewDatabase(gok.WithDatabaseKDBXVersion3())
	raw.Credentials, _ = nativeCredentials(creds)
	for i := range binaryCount {
		raw.Content.Meta.Binaries = append(raw.Content.Meta.Binaries, gok.Binary{
			ID:         i,
			Content:    []byte(base64.StdEncoding.EncodeToString(compressed.Bytes())),
			Compressed: w.NewBoolWrapper(true),
		})
	}
	raw.Content.Root.Groups[0].Entries = nil
	entry := mustNewEntry()
	setNativeValue(&entry, "Title", "Files", false)
	for i := range references {
		entry.Binaries = append(entry.Binaries, raw.Content.Meta.Binaries[i%binaryCount].CreateReference("file"))
	}
	raw.Content.Root.Groups[0].Entries = append(raw.Content.Root.Groups[0].Entries, entry)
	if err := writeNativeFileExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	opened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Clear)
	return opened, backend, creds, opened.Entries[0].UUID
}

func TestAttachmentSizesCachesRepeatedCompressedReferences(t *testing.T) {
	db, backend, creds, entryID := compressedFixture(t, 1, 10)
	sizes, err := backend.AttachmentSizes(context.Background(), db, creds, entryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sizes) != 10 {
		t.Fatalf("sizes = %d, want 10", len(sizes))
	}
	for i, size := range sizes {
		if size != 64<<20 {
			t.Fatalf("sizes[%d] = %d, want %d", i, size, 64<<20)
		}
	}
}

func TestAttachmentSizesBoundsDistinctCompressedScan(t *testing.T) {
	db, backend, creds, entryID := compressedFixture(t, 5, 5)
	_, err := backend.AttachmentSizes(context.Background(), db, creds, entryID)
	if err == nil || !strings.Contains(err.Error(), "scan limit") {
		t.Fatalf("AttachmentSizes error = %v, want scan limit rejection", err)
	}
}
