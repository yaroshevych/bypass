package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bypass/internal/clipboard"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestSaveFocusedAttachment(t *testing.T) {
	dir := t.TempDir()
	backend := &extrasTestBackend{exportData: []byte("attachment contents")}
	m := newExtrasTestModel(t, extrasEntryDB(filepath.Join(dir, "vault.kdbx")), backend)
	defer m.Close()
	m.ws.ActiveSession().ReadOnly = true
	v := m.ws.ActiveView()
	v.Focus, v.FieldIndex = 2, len(m.fieldNames())
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	state := m.extras
	dest := filepath.Join(dir, "document.pdf")
	if state == nil || state.action != "save" || state.input.value() != dest {
		t.Fatalf("save dialog did not default to vault directory: %#v", state)
	}
	if !strings.Contains(ansi.Strip(strings.Join(m.attachmentLines(state), "\n")), "SAVE ATTACHMENT") {
		t.Fatalf("save dialog title missing: %q", ansi.Strip(strings.Join(m.attachmentLines(state), "\n")))
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not start save")
	}
	m.Update(cmd())
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "attachment contents" {
		t.Fatalf("saved data %q: %v", data, err)
	}
	info, err := os.Stat(dest)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("save permissions: %v", err)
	}
	if m.extras != nil {
		t.Fatal("save dialog did not close after success")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.extras == nil || !strings.Contains(m.extras.err, "already exists") {
		t.Fatal("existing file was not protected")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.extras != nil {
		t.Fatal("escape did not close save dialog")
	}
}

func TestSaveRejectsAmbiguousAttachment(t *testing.T) {
	db := extrasEntryDB(filepath.Join(t.TempDir(), "vault.kdbx"))
	db.Entries[0].AttachmentNames = []string{"duplicate.txt", "duplicate.txt"}
	backend := &extrasTestBackend{}
	m := newExtrasTestModel(t, db, backend)
	defer m.Close()
	m.ws.ActiveView().Focus, m.ws.ActiveView().FieldIndex = 2, len(m.fieldNames())+1
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if m.extras != nil || backend.exportCalls != 0 || !strings.Contains(m.notice, "duplicate") {
		t.Fatal("ambiguous attachment save was not rejected")
	}
}

func TestAttachmentManagementExportRejectsAmbiguousName(t *testing.T) {
	db := extrasEntryDB(filepath.Join(t.TempDir(), "vault.kdbx"))
	db.Entries[0].AttachmentNames = []string{"first.txt", "same.txt", "same.txt"}
	backend := &extrasTestBackend{exportData: []byte("contents")}
	m := newExtrasTestModel(t, db, backend)
	defer m.Close()
	m.openAttachments()
	m.extras.selected = 2
	m.extrasKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if m.extras == nil || m.extras.phase != "" || m.extras.action != "" || !strings.Contains(m.extras.err, "duplicate") {
		t.Fatalf("ambiguous export was not rejected in the list: %#v", m.extras)
	}
	if backend.exportCalls != 0 {
		t.Fatal("ambiguous export fetched attachment contents")
	}
}

func TestAttachmentExportRechecksDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	db := extrasEntryDB(filepath.Join(dir, "vault.kdbx"))
	db.Entries[0].AttachmentNames = []string{"same.txt", "same.txt"}
	backend := &extrasTestBackend{exportData: []byte("first")}
	m := newExtrasTestModel(t, db, backend)
	defer m.Close()
	session := m.ws.ActiveSession()
	state := &extraState{mode: extraAttachments, sessionID: session.ID, entryUUID: db.Entries[0].UUID, groupUUID: db.Entries[0].GroupUUID, action: "export", targetName: "same.txt", targetIndex: 1, path: filepath.Join(dir, "out")}
	m.extras = state
	if cmd := m.startAttachmentExport(state); cmd != nil || backend.exportCalls != 0 || !strings.Contains(state.err, "duplicate") {
		t.Fatal("export did not recheck duplicate attachment names")
	}
}

func TestSaveDialogResponsive(t *testing.T) {
	for _, appearance := range []string{"classic", "compact"} {
		for _, size := range [][2]int{{48, 16}, {80, 24}} {
			m := newExtrasTestModel(t, extrasEntryDB(filepath.Join(t.TempDir(), "vault.kdbx")), &extrasTestBackend{})
			m.width, m.height, m.settings.Appearance = size[0], size[1], appearance
			m.ws.ActiveView().Focus, m.ws.ActiveView().FieldIndex = 2, len(m.fieldNames())
			m.saveFocusedAttachment()
			view := ansi.Strip(strings.Join(m.attachmentLines(m.extras), "\n"))
			for _, label := range []string{"SAVE ATTACHMENT", "Save to", "enter save", "esc cancel"} {
				if !strings.Contains(view, label) {
					t.Errorf("%s %v: missing %q", appearance, size, label)
				}
			}
			m.Close()
		}
	}
}

func TestCopyFocusedAttachmentFilename(t *testing.T) {
	db := extrasEntryDB(filepath.Join(t.TempDir(), "vault.kdbx"))
	db.Entries[0].AttachmentNames = []string{"first.pdf", "second file.txt"}
	backend := &extrasTestBackend{}
	m := newExtrasTestModel(t, db, backend)
	driver := &memoryClipboard{}
	m.clipboard = clipboard.New(driver)
	defer m.Close()
	m.ws.ActiveView().Focus, m.ws.ActiveView().FieldIndex = 2, len(m.fieldNames())+1
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	if cmd == nil {
		t.Fatal("copy did not start")
	}
	execute(t, m, cmd)
	if string(driver.value) != "second file.txt" {
		t.Fatalf("copied %q", driver.value)
	}
	if backend.exportCalls != 0 {
		t.Fatal("copy fetched attachment content")
	}
	if strings.Contains(m.notice, "second file.txt") {
		t.Fatal("copy notice exposed filename")
	}
}
