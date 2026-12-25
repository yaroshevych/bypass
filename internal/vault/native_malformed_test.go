package vault

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeOpenRejectsMalformedKDBX(t *testing.T) {
	path := filepath.Join(t.TempDir(), "malformed.kdbx")
	data := []byte{0x03, 0xd9, 0xa2, 0x9a, 0x67, 0xfb, 0x4b, 0xb5, 0x01, 0x00, 0x03, 0x00, 0x03, 0x01, 0x00, 0x01}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if db, err := NewBackend().Open(context.Background(), path, Credentials{Password: []byte("fixture")}); err == nil {
		db.Clear()
		t.Fatal("accepted malformed KDBX")
	}
}
