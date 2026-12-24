package vault

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func verifyKeePassXCAttachment(t *testing.T, path string, password []byte, entry, name string, want []byte) {
	t.Helper()
	cli, err := exec.LookPath("keepassxc-cli")
	if err != nil {
		t.Skip("keepassxc-cli is required for independent attachment verification")
	}
	out := filepath.Join(t.TempDir(), "attachment")
	cmd := exec.Command(cli, "attachment-export", path, entry, name, out)
	cmd.Stdin = bytes.NewReader(append(bytes.Clone(password), '\n'))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("KeePassXC attachment export failed: %v: %s", err, output)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("KeePassXC exported %d bytes; want %d", len(got), len(want))
	}
}
