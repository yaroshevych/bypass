package ui

import (
	wipebuf "bypass/internal/secret"
	dialogrender "bypass/internal/ui/dialog"
	"bypass/internal/vault"
	"bypass/internal/workspace"
	"context"
	"errors"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const attachmentInputLimit = 32 << 20

func (m *Model) openAttachments() tea.Cmd {
	m.recordItemUse()
	m.hideReveal()
	session, entry := m.extraTarget()
	if session == nil || entry == nil {
		m.setNotice("select an entry first", true)
		return nil
	}
	m.clearExtras()
	m.extras = &extraState{mode: extraAttachments, sessionID: session.ID, entryUUID: entry.UUID, groupUUID: entry.GroupUUID}
	return nil
}

// saveFocusedAttachment opens a destination field for the selected attachment.
func (m *Model) saveFocusedAttachment() tea.Cmd {
	session, entry := m.extraTarget()
	if session == nil || entry == nil || !m.attachmentFocused() {
		return nil
	}
	index := m.ws.ActiveView().FieldIndex - len(m.fieldNames())
	if index < 0 || index >= len(entry.AttachmentNames) {
		return nil
	}
	name := entry.AttachmentNames[index]
	for i, other := range entry.AttachmentNames {
		if i != index && other == name {
			m.setNotice("can't save attachments with duplicate names", true)
			return nil
		}
	}
	m.hideReveal()
	m.clearExtras()
	state := &extraState{mode: extraAttachments, sessionID: session.ID, entryUUID: entry.UUID, groupUUID: entry.GroupUUID, action: "save", phase: "path", targetName: name, targetIndex: index}
	state.input.set(filepath.Join(filepath.Dir(session.Path), filepath.Base(name)))
	m.extras = state
	return nil
}

func (m *Model) attachmentContent(state *extraState) ([]listComponentOutput, string, int, string) {
	session, entry := m.currentExtraEntry(state)
	if session == nil || entry == nil {
		return nil, "", min(72, m.width-4), "Entry is no longer available."
	}
	var body []listComponentOutput
	appendText := func(lines ...string) {
		for _, line := range lines {
			body = append(body, listComponentOutput{text: line, item: -1})
		}
	}
	if state.phase == "path" {
		label := "Import source path"
		if state.action == "export" {
			label = "Plaintext export destination"
		} else if state.action == "save" {
			label = "Save to"
		}
		fieldWidth := m.dialogInnerWidth(min(76, m.width-4))
		appendText("")
		appendText(renderStackedInputField(inputFieldView{
			label: label, value: &state.input, focused: true, indent: 1,
		}, fieldWidth, m.compactAppearance(), m.colors())...)
		appendText("")
	} else if strings.HasPrefix(state.phase, "confirm-") {
		appendText(m.attachmentConfirmation(state)...)
	} else {
		writable := m.extrasWritable(session)
		appendText(m.colors().secondary.Render("a add · r replace · d remove · e export · Esc close"), "")
		capacity := m.attachmentListCapacity()
		items := len(entry.AttachmentNames) + 1
		start := viewportOffset(state.selected, items, capacity, state.offset)
		start, end := viewportRange(items, capacity, start)
		rows := make([]listComponentRow, 0, capacity)
		for i := start; i < end; i++ {
			label := ""
			if i == 0 {
				label = "Add Attachment…"
			} else {
				label = safe(entry.AttachmentNames[i-1])
			}
			rows = append(rows, listComponentRow{kind: listComponentItem, item: i, text: label, selected: state.selected == i, activeFill: true, pillSelected: true})
		}
		if m.compactAppearance() {
			for _, row := range m.renderListComponent(rows, listComponentOptions{
				width: m.dialogInnerWidth(min(76, m.width-4)), compact: true, ascii: m.settings.ASCII,
				focused: true, sidebar: true,
			}) {
				body = append(body, row)
			}
		} else {
			for _, row := range rows {
				label := row.text
				if row.selected {
					label = m.colors().active.Render("› " + label)
				} else {
					label = "  " + label
				}
				body = append(body, listComponentOutput{text: label, item: row.item})
			}
		}
		if !writable {
			appendText("", m.colors().secondary.Render("Read only · R enables writes"))
		}
	}
	footer := "a add · r replace · d remove · e export"
	if state.phase == "path" {
		if state.action == "save" {
			footer = "enter save · esc cancel"
		} else {
			footer = ""
		}
	} else if strings.HasPrefix(state.phase, "confirm-") {
		footer = "←→ choose"
	} else if state.loading {
		footer = ""
	}
	return body, footer, min(76, m.width-4), state.err
}

func (m *Model) attachmentLines(state *extraState) []string {
	rows, footer, width, message := m.attachmentContent(state)
	body, _ := listContent(rows)
	title := "Attachments"
	if state.action == "save" {
		title = "Save Attachment"
	}
	return m.overlayError(title, body, footer, message, width, -1, -1)
}

func (m *Model) attachmentListCapacity() int {
	opts := m.dialogOptions()
	opts.Mode, opts.Width, opts.StatusBar = dialogrender.Overlay, min(76, m.width-4), "a add · r replace · d remove · e export"
	reserved := 2
	if m.extras != nil {
		opts.Error = safe(m.extras.err)
		if session, _ := m.currentExtraEntry(m.extras); !m.extrasWritable(session) {
			reserved += 2
		}
	}
	return max(1, dialogrender.ContentCapacity(opts)-reserved)
}

func (m *Model) attachmentConfirmation(state *extraState) []string {
	switch state.phase {
	case "confirm-replace":
		return m.confirmationChoice(state, []string{fmt.Sprintf("Replace attachment %q with %q?", safe(state.targetName), safe(filepath.Base(state.path))), "The vault is backed up before the change."})
	case "confirm-remove":
		return m.confirmationChoice(state, []string{fmt.Sprintf("Remove attachment %q?", safe(state.targetName)), "This change creates an encrypted backup."})
	case "confirm-export":
		return m.confirmationChoice(state, []string{"Export attachment as plaintext to:", safe(state.path), "Confirm only if this destination is appropriate."})
	default:
		return nil
	}
}

func (m *Model) extrasWritable(session *workspace.Session) bool {
	if session == nil || session.Core == nil {
		return false
	}
	writer := session.Core.CanApply()
	return session.Database() != nil && !session.ReadOnly && !session.Stale && !m.writing && m.settings.BackupDir != "" && writer
}

func (m *Model) attachmentListKey(k tea.KeyMsg) tea.Cmd {
	state := m.extras
	session, entry := m.currentExtraEntry(state)
	if session == nil || entry == nil {
		m.clearExtras()
		return nil
	}
	switch k.String() {
	case "esc":
		m.clearExtras()
	case "up", "k":
		state.selected = max(0, state.selected-1)
		state.offset = viewportOffset(state.selected, len(entry.AttachmentNames)+1, m.attachmentListCapacity(), state.offset)
	case "down", "j":
		state.selected = min(len(entry.AttachmentNames), state.selected+1)
		state.offset = viewportOffset(state.selected, len(entry.AttachmentNames)+1, m.attachmentListCapacity(), state.offset)
	case "a":
		if !m.extrasWritable(session) {
			state.err = "Attachment changes require write access and an encrypted backup location."
			return nil
		}
		state.action, state.targetName, state.phase = "add", "", "path"
		state.confirmProceed = false
		state.input.clear()
		state.err = ""
	case "r":
		if state.selected == 0 || !m.extrasWritable(session) {
			state.err = "Select an attachment and enable writes first."
			return nil
		}
		state.action, state.targetName, state.targetIndex, state.phase = "replace", entry.AttachmentNames[state.selected-1], state.selected-1, "path"
		state.confirmProceed = false
		state.input.clear()
		state.err = ""
	case "d", "delete":
		if state.selected == 0 || !m.extrasWritable(session) {
			state.err = "Select an attachment and enable writes first."
			return nil
		}
		state.action, state.targetName, state.targetIndex, state.phase = "remove", entry.AttachmentNames[state.selected-1], state.selected-1, "confirm-remove"
		state.confirmProceed = false
		state.err = ""
	case "e":
		if state.selected == 0 {
			state.err = "Select an attachment to export."
			return nil
		}
		index := state.selected - 1
		name := entry.AttachmentNames[index]
		if attachmentNameIsAmbiguous(entry.AttachmentNames, index) {
			state.err = "Can't export attachments with duplicate names."
			return nil
		}
		state.action, state.targetName, state.targetIndex, state.phase = "export", name, index, "path"
		state.confirmProceed = false
		state.input.clear()
		state.err = ""
	}
	return nil
}

func (m *Model) attachmentPathKey(k tea.KeyMsg) tea.Cmd {
	state := m.extras
	switch k.String() {
	case "esc":
		if state.action == "save" {
			m.clearExtras()
			return nil
		}
		state.phase, state.action, state.path, state.targetName = "", "", "", ""
		state.input.clear()
		state.err = ""
	case "enter":
		path := strings.TrimSpace(state.input.value())
		if path == "" {
			state.err = "Enter a file path."
			return nil
		}
		path = expandPath(path)
		if !filepath.IsAbs(path) {
			path, _ = filepath.Abs(path)
		}
		if state.action == "export" || state.action == "save" {
			if _, err := os.Lstat(path); err == nil || !errors.Is(err, os.ErrNotExist) {
				state.err = "Destination already exists or cannot be checked; choose another path."
				return nil
			}
			state.path = path
			if state.action == "save" {
				return m.startAttachmentExport(state)
			}
			state.phase = "confirm-export"
			state.confirmProceed = false
			state.err = ""
			return nil
		}
		name := filepath.Base(path)
		if name == "." || name == string(filepath.Separator) || name == "" {
			state.err = "Choose a regular file."
			return nil
		}
		if _, err := attachmentFileSize(path); err != nil {
			state.err = "Source must be a readable regular file no larger than 32 MiB."
			return nil
		}
		state.path = path
		if state.action == "replace" || attachmentExists(m, state, name) {
			state.targetName = nameIf(state.action == "replace", state.targetName, name)
			state.phase = "confirm-replace"
			state.confirmProceed = false
		} else {
			state.targetName = name
			return m.commitAttachmentImport(state)
		}
		state.err = ""
		return nil
	default:
		state.input.update(k)
		state.err = ""
	}
	return nil
}

func nameIf(condition bool, a, b string) string {
	if condition {
		return a
	}
	return b
}

func attachmentExists(m *Model, state *extraState, name string) bool {
	_, entry := m.currentExtraEntry(state)
	if entry == nil {
		return false
	}
	for _, existing := range entry.AttachmentNames {
		if existing == name {
			return true
		}
	}
	return false
}

func attachmentFileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > attachmentInputLimit {
		return 0, errors.New("invalid attachment file")
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > attachmentInputLimit {
		return 0, errors.New("invalid attachment file")
	}
	return info.Size(), nil
}

func (m *Model) commitAttachmentImport(state *extraState) tea.Cmd {
	session, _ := m.currentExtraEntry(state)
	if !m.extrasWritable(session) {
		state.err = "Attachment changes require write access and an encrypted backup location."
		return nil
	}
	if _, err := attachmentFileSize(state.path); err != nil {
		state.err = "Source must be a readable regular file no larger than 32 MiB."
		return nil
	}
	file, err := os.Open(state.path)
	if err != nil {
		state.err = "Could not read attachment source."
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, attachmentInputLimit+1))
	if err != nil || len(data) > attachmentInputLimit {
		wipebuf.Wipe(data)
		state.err = "Source must be a readable regular file no larger than 32 MiB."
		return nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		wipebuf.Wipe(data)
		state.err = "Source must be a readable regular file no larger than 32 MiB."
		return nil
	}
	kind := vault.AddAttachment
	if state.phase == "confirm-replace" || state.action == "replace" {
		kind = vault.ReplaceAttachment
	}
	changeData := append([]byte(nil), data...)
	wipebuf.Wipe(data)
	change := vault.Change{Kind: kind, EntryUUID: state.entryUUID, GroupUUID: state.groupUUID, AttachmentName: state.targetName, AttachmentData: changeData}
	if kind == vault.ReplaceAttachment {
		index := state.targetIndex
		change.AttachmentIndex = &index
	}
	state.phase = "working"
	state.loading = true
	state.err = ""
	return m.apply(change)
}

func (m *Model) attachmentConfirmKey(k tea.KeyMsg) tea.Cmd {
	state := m.extras
	switch k.String() {
	case "esc":
		state.phase, state.action, state.path, state.targetName = "", "", "", ""
		state.confirmProceed = false
		state.loading = false
		state.err = ""
	case "left", "right", "tab", "shift+tab":
		state.confirmProceed = !state.confirmProceed
	case "enter":
		if !state.confirmProceed {
			state.phase, state.action, state.path, state.targetName = "", "", "", ""
			state.input.clear()
			state.err = ""
			return nil
		}
		switch state.phase {
		case "confirm-replace":
			return m.commitAttachmentImport(state)
		case "confirm-remove":
			session, _ := m.currentExtraEntry(state)
			if !m.extrasWritable(session) {
				state.err = "Attachment changes require write access and an encrypted backup location."
				return nil
			}
			state.phase = "working"
			state.loading = true
			index := state.targetIndex
			return m.apply(vault.Change{Kind: vault.RemoveAttachment, EntryUUID: state.entryUUID, GroupUUID: state.groupUUID, AttachmentName: state.targetName, AttachmentIndex: &index})
		case "confirm-export":
			return m.startAttachmentExport(state)
		}
	}
	return nil
}

func (m *Model) startAttachmentExport(state *extraState) tea.Cmd {
	session, entry := m.currentExtraEntry(state)
	if session == nil || session.Core == nil || !session.Core.CanExportAttachment() {
		state.err = "Attachment export is not supported by this backend."
		return nil
	}
	if entry == nil {
		state.err = "Entry is no longer available."
		return nil
	}
	if attachmentNameIsAmbiguous(entry.AttachmentNames, state.targetIndex) || state.targetIndex < 0 || state.targetIndex >= len(entry.AttachmentNames) || entry.AttachmentNames[state.targetIndex] != state.targetName {
		state.err = "Can't export attachments with duplicate or changed names."
		return nil
	}
	if _, err := os.Lstat(state.path); err == nil || !errors.Is(err, os.ErrNotExist) {
		state.err = "Destination already exists or cannot be checked; choose another path."
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	state.cancel = cancel
	state.loading = true
	state.err = ""
	snapshot := session.Core.ReadSnapshot()
	if snapshot == nil {
		cancel()
		state.cancel = nil
		state.loading = false
		state.err = "Entry is no longer available."
		return nil
	}
	entryID, name, path := entry.UUID, state.targetName, state.path
	core := session.Core
	resources := newJobResources(ctx, snapshot.Clear)
	return func() tea.Msg {
		if !resources.start() {
			return extrasExportMsg{state: state, err: ctx.Err()}
		}
		defer resources.done()
		err := core.ExportAttachmentToFile(ctx, snapshot, entryID, name, path)
		return extrasExportMsg{state: state, err: err}
	}
}

func attachmentNameIsAmbiguous(names []string, index int) bool {
	if index < 0 || index >= len(names) {
		return false
	}
	for i, name := range names {
		if i != index && name == names[index] {
			return true
		}
	}
	return false
}
