//go:build integration

package evals

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"bypass/internal/vault"
	"bypass/internal/vaulttest"

	gok "github.com/tobischo/gokeepasslib/v3"
)

func TestInteractiveAttachmentImportRenameExportAndReopen(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRealVault(e)

	const originalName = "attachment-source.bin"
	const renamedName = "attachment-renamed.bin"
	original := []byte{0, 255, 65, 0, 128, 120}
	importPath := filepath.Join(e.root, "attachment-source.bin")
	if err := os.WriteFile(importPath, original, 0600); err != nil {
		t.Fatal("write import fixture:", err)
	}

	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry")
	e.key("Right")
	e.key("e")
	e.mustShow("Generate Password", "Seed Entry")
	clickEditorAttachments(t, e, "Attachments (0)")
	e.mustShow("No attachments", "Add New…")
	e.key("a")
	e.mustShow("Attachment", "File name")
	e.typeText(importPath)
	e.key("C-s")
	e.mustShow(originalName)
	e.key("Down") // Add New
	e.key("Down") // Save
	e.key("Enter")
	e.mustShow("Seed Entry", "Attachments (1)")
	e.key("C-s")
	e.waitFor("attachment import saved", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "saved · backup created") && !strings.Contains(screen, "Generate Password")
	})

	// Rename the imported attachment in the editor while preserving its bytes.
	e.key("Right")
	e.key("e")
	e.mustShow("Generate Password", "Seed Entry")
	clickEditorAttachments(t, e, "Attachments (1)")
	e.mustShow(originalName)
	e.key("Enter")
	e.mustShow("Attachment", "File name")
	e.key("C-u")
	e.typeText(renamedName)
	e.key("C-s")
	e.mustShow(renamedName)
	e.key("Down")
	e.key("Down")
	e.key("Enter")
	e.mustShow("Seed Entry", "Attachments (1)")
	e.key("C-s")
	e.waitFor("attachment rename saved", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "saved · backup created") && !strings.Contains(screen, "Generate Password")
	})

	// Export from the focused attachment field in the entry details pane.
	clickVisibleText(t, e, renamedName)
	e.mustShow(renamedName)
	e.key("x")
	e.mustShow("SAVE ATTACHMENT", "Save to")
	exportPath := filepath.Join(e.root, "attachment-export.bin")
	e.key("C-u")
	e.typeText(exportPath)
	e.key("Enter")
	e.waitFor("attachment export", func() bool {
		data, err := os.ReadFile(exportPath)
		return err == nil && bytes.Equal(data, original)
	})
	e.mustShow("Seed Entry")

	// Lock and unlock the running session, then independently reopen the vault.
	e.key("L")
	e.mustShow("Vault locked")
	e.key("Enter")
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry")
	e.key("q")
	e.waitForCleanQuit()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	creds := vault.Credentials{Password: []byte(fixturePassword)}
	defer creds.Clear()
	backend := vaulttest.NewBackend()
	db, err := backend.Open(ctx, e.realDB, creds)
	if err != nil {
		t.Fatal("independent reopen after lock:", err)
	}
	defer db.Clear()
	if len(db.Entries) != 1 || db.Entries[0].Get("Title") != "Seed Entry" || db.Entries[0].Get("UserName") != "seed-user" || db.Entries[0].Get("Notes") != "synthetic seed note" {
		t.Fatal("attachment workflow changed unrelated entry data")
	}
	if len(db.Entries[0].AttachmentNames) != 1 || db.Entries[0].AttachmentNames[0] != renamedName {
		t.Fatalf("persisted attachment names: %v", db.Entries[0].AttachmentNames)
	}
	data, err := backend.ExportAttachment(ctx, db, creds, db.Entries[0].UUID, renamedName)
	if err != nil || !bytes.Equal(data, original) {
		clear(data)
		t.Fatal("independent reopen did not preserve attachment bytes")
	}
	clear(data)
}

func TestInteractiveTextAttachmentPreviewAndDeleteDraft(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRealVault(e)
	const name = "synthetic-preview.txt"
	content := "synthetic preview line one\nsynthetic preview line two\nsynthetic preview line three\nsynthetic preview line four\nsynthetic preview line five\nsynthetic preview line six\nsynthetic preview line seven\nsynthetic preview line eight\nsynthetic preview line nine\nsynthetic preview line ten\nsynthetic preview line eleven\nsynthetic preview line twelve\n"
	path := filepath.Join(e.root, name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal("write text preview fixture:", err)
	}

	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry")
	e.key("Right")
	e.key("e")
	e.mustShow("Generate Password", "Seed Entry")
	clickEditorAttachments(t, e, "Attachments (0)")
	e.key("a")
	e.mustShow("Attachment", "File name")
	e.typeText(path)
	e.key("C-s")
	e.key("Down")
	e.key("Down")
	e.key("Enter")
	e.mustShow("Seed Entry", "Attachments (1)")
	e.key("C-s")
	e.waitFor("text attachment import saved", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "saved · backup created") && !strings.Contains(screen, "Generate Password")
	})

	clickVisibleText(t, e, name)
	e.key("v")
	e.mustShow("synthetic preview line one", "synthetic preview line two")
	e.key("Down")
	e.mustShow("synthetic preview line three")
	e.escapeClosed("synthetic preview line three")
	e.mustShow("Seed Entry", name)

	// Delete in the editor draft and cancel the attachment dialog. The row must
	// return when the editor is reopened.
	e.key("Right")
	e.key("e")
	e.mustShow("Generate Password", "Seed Entry")
	clickEditorAttachments(t, e, "Attachments (1)")
	e.key("Enter")
	e.mustShow("Attachment", name, "Delete")
	e.key("Tab")
	e.key("Tab")
	e.key("Enter")
	e.mustShow("No attachments", "Save", "Cancel")
	e.escapeClosed("No attachments")
	e.mustShow("Seed Entry", "Attachments (1)")

	// Repeat the removal and save both dialog layers.
	e.key("Right")
	e.key("e")
	clickEditorAttachments(t, e, "Attachments (1)")
	e.key("Enter")
	e.key("Tab")
	e.key("Tab")
	e.key("Enter")
	e.mustShow("No attachments", "Save", "Cancel")
	e.key("Down")
	e.key("Enter")
	e.mustShow("Seed Entry", "Attachments (0)")
	e.key("C-s")
	e.waitFor("text attachment deletion saved", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "saved · backup created") && !strings.Contains(screen, "Generate Password")
	})
	e.key("q")
	e.waitForCleanQuit()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	creds := vault.Credentials{Password: []byte(fixturePassword)}
	defer creds.Clear()
	backend := vaulttest.NewBackend()
	db, err := backend.Open(ctx, e.realDB, creds)
	if err != nil {
		t.Fatal("independent reopen after attachment deletion:", err)
	}
	defer db.Clear()
	if len(db.Entries) != 1 || len(db.Entries[0].AttachmentNames) != 0 {
		t.Fatalf("persisted attachment names after deletion: %v", db.Entries[0].AttachmentNames)
	}
}

func clickEditorAttachments(t *testing.T, e *evalSession, label string) {
	t.Helper()
	clickVisibleText(t, e, label)
}

func clickVisibleText(t *testing.T, e *evalSession, label string) {
	t.Helper()
	rows := strings.Split(e.capture(), "\n")
	for y, row := range rows {
		if x := strings.Index(row, label); x >= 0 {
			column := utf8.RuneCountInString(row[:x]) + 1
			mouse := "\x1b[<0;" + strconv.Itoa(column) + ";" + strconv.Itoa(y+1)
			e.typeText(mouse + "M" + mouse + "m")
			return
		}
	}
	t.Fatalf("editor attachment action %q missing from screen", label)
}

// Duplicate names can exist in vaults created by other applications. The
// management dialog is currently hidden, so exercise the available save path.
func TestDuplicateAttachmentSaveIsRejectedTmux(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRealVault(e)
	raw, err := os.ReadFile(e.realDB)
	if err != nil {
		t.Fatal(err)
	}
	db, err := gok.NewDatabase()
	if err != nil {
		t.Fatal(err)
	}
	db.Credentials = gok.NewPasswordCredentials(fixturePassword)
	if err := gok.NewDecoder(bytes.NewReader(raw)).Decode(db); err != nil {
		t.Fatal(err)
	}
	entry := &db.Content.Root.Groups[0].Entries[0]
	first := db.AddBinary([]byte("first synthetic attachment"))
	ref1 := first.CreateReference("duplicate.txt")
	second := db.AddBinary([]byte("second synthetic attachment"))
	entry.Binaries = append(entry.Binaries, ref1, second.CreateReference("duplicate.txt"))
	var encoded bytes.Buffer
	if err := gok.NewEncoder(&encoded).Encode(db); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.realDB, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry", "duplicate.txt")
	clickVisibleTextOccurrence(t, e, "duplicate.txt", 1)
	e.key("x")
	e.mustShow("can't save attachments with duplicate names")
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.realDB), "duplicate.txt")); !os.IsNotExist(err) {
		t.Fatal("ambiguous attachment was exported")
	}
}
