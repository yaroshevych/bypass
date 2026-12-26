package ui

import (
	wipebuf "bypass/internal/secret"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"bypass/internal/session"
	dialogrender "bypass/internal/ui/dialog"
	"bypass/internal/vault"
	"bypass/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type lifecycleState struct {
	kind, sessionID, err string
	inputs               []input
	focus, offset        int
	confirm, proceed     bool
	busy                 bool
	request              uint64
	lines                []string
}

type lifecycleMsg struct {
	id              uint64
	kind, sessionID string
	db              *vault.Database
	credentials     vault.Credentials
	info            vault.DatabaseInfo
	err             error
}

func (m *Model) clearLifecycle() {
	if m.lifecycle == nil {
		return
	}
	if m.lifecycle.busy && m.lifecycle.request == m.operation {
		m.cancelOperation()
	}
	for i := range m.lifecycle.inputs {
		m.lifecycle.inputs[i].clear()
	}
	m.lifecycle.lines = nil
	m.lifecycle = nil
}

func (m *Model) openCreateVault() tea.Cmd {
	if len(m.ws.Views) >= workspace.MaxTabs {
		m.setNotice("max 9 tabs · close one to create a vault", false)
		return nil
	}
	if m.readOnly {
		m.setNotice("restart without --read-only to create a vault", true)
		return nil
	}
	if !m.service.CanCreateVault() {
		m.setNotice("backend can't create vaults", true)
		return nil
	}
	m.hideReveal()
	m.clearExtras()
	m.clearLifecycle()
	m.lifecycle = &lifecycleState{kind: "create", inputs: make([]input, 5)}
	return nil
}

func (m *Model) openCredentials() tea.Cmd {
	if !m.writable() {
		return nil
	}
	s := m.ws.ActiveSession()
	if s == nil || s.Core == nil {
		return nil
	}
	_, yubiKey := s.Core.CredentialMetadata()
	if yubiKey != "" {
		m.setNotice("backend can't change hardware-factor credentials", true)
		return nil
	}
	if s.Core == nil || !s.Core.CanChangeCredentials() {
		m.setNotice("backend can't change vault credentials", true)
		return nil
	}
	m.hideReveal()
	m.clearExtras()
	m.clearLifecycle()
	m.lifecycle = &lifecycleState{kind: "credentials", sessionID: s.ID, inputs: make([]input, 3)}
	keyFile, _ := s.Core.CredentialMetadata()
	m.lifecycle.inputs[2].set(keyFile)
	return nil
}

func (m *Model) openDatabaseInfo() tea.Cmd {
	s := m.ws.ActiveSession()
	if s == nil || s.Database() == nil {
		return nil
	}
	if s.Core == nil || !s.Core.CanInspectDatabase() {
		m.setNotice("database info unavailable", true)
		return nil
	}
	m.hideReveal()
	m.clearExtras()
	m.clearLifecycle()
	m.lifecycle = &lifecycleState{kind: "info", sessionID: s.ID, busy: true}
	id := m.beginOperation(s.ID)
	m.lifecycle.request = id
	ctx := m.operationContext()
	snapshot := s.Core.Snapshot()
	if snapshot == nil {
		m.clearLifecycle()
		return nil
	}
	resources := newJobResources(ctx, snapshot.Clear)
	return func() tea.Msg {
		if !resources.start() {
			return lifecycleMsg{id: id, kind: "info", sessionID: s.ID, err: ctx.Err()}
		}
		defer resources.done()
		msg := lifecycleMsg{id: id, kind: "info", sessionID: s.ID}
		msg.info, msg.err = s.Core.InfoDatabase(ctx, snapshot)
		return msg
	}
}

func (m *Model) lifecycleCredentials() (vault.Credentials, error) {
	l := m.lifecycle
	passwordIndex := 0
	if l.kind == "create" {
		passwordIndex = 1
	}
	password, confirmation := l.inputs[passwordIndex].bytes(), l.inputs[passwordIndex+1].bytes()
	defer wipebuf.Wipe(confirmation)
	if !bytes.Equal(password, confirmation) {
		wipebuf.Wipe(password)
		return vault.Credentials{}, fmt.Errorf("Passwords do not match.")
	}
	keyFile := strings.TrimSpace(l.inputs[passwordIndex+2].value())
	if len(password) == 0 && keyFile == "" {
		wipebuf.Wipe(password)
		return vault.Credentials{}, fmt.Errorf("Set a password or select an existing key file.")
	}
	if bytes.ContainsAny(password, "\r\n\x00") {
		wipebuf.Wipe(password)
		return vault.Credentials{}, fmt.Errorf("Password cannot contain line breaks.")
	}
	return vault.Credentials{Password: password, KeyFile: keyFile, NoPassword: len(password) == 0}, nil
}

func (m *Model) submitLifecycle() tea.Cmd {
	l := m.lifecycle
	creds, err := m.lifecycleCredentials()
	if err != nil {
		l.err = err.Error()
		return nil
	}
	if l.kind == "create" {
		path := strings.TrimSpace(l.inputs[0].value())
		if path == "" || !strings.EqualFold(filepath.Ext(path), ".kdbx") {
			creds.Clear()
			l.err = "Choose a new .kdbx file path."
			return nil
		}
		path = expandPath(path)
		options := vault.CreateOptions{}
		if raw := strings.TrimSpace(l.inputs[4].value()); raw != "" {
			options.DecryptionTimeMS, err = strconv.Atoi(raw)
			if err != nil || options.DecryptionTimeMS < 100 || options.DecryptionTimeMS > 5000 {
				creds.Clear()
				l.err = "Unlock time must be between 100 and 5000 milliseconds."
				return nil
			}
		}
		service := m.service
		if !service.CanCreateVault() {
			creds.Clear()
			l.err = "Vault creation is unavailable."
			return nil
		}
		id := m.beginOperation("")
		ctx := m.operationContext()
		l.busy, l.request, l.err = true, id, ""
		resources := newJobResources(ctx, creds.Clear)
		return func() tea.Msg {
			if !resources.start() {
				return lifecycleMsg{id: id, kind: "create", err: ctx.Err()}
			}
			defer resources.done()
			db, err := service.CreateVault(ctx, path, creds, options)
			return lifecycleMsg{id: id, kind: "create", db: db, credentials: creds.Clone(), err: err}
		}
	}
	if !l.confirm {
		creds.Clear()
		l.confirm, l.proceed = true, false
		return nil
	}
	s := m.ws.Sessions[l.sessionID]
	if s == nil || s.Database() == nil || s.ReadOnly || s.Stale {
		creds.Clear()
		l.err = "Unlock and reload a writable vault before changing credentials."
		return nil
	}
	if s.Core == nil || !s.Core.CanChangeCredentials() {
		creds.Clear()
		l.err = "Credential changes are unavailable."
		return nil
	}
	snapshot := s.Core.Snapshot()
	if snapshot == nil {
		creds.Clear()
		l.err = "Unlock and reload a writable vault before changing credentials."
		return nil
	}
	id := m.beginOperation(s.ID)
	ctx := m.operationContext()
	l.busy, l.request, l.err = true, id, ""
	sessionID, backupDir := s.ID, m.settings.BackupDir
	resources := newJobResources(ctx, func() { snapshot.Clear(); creds.Clear() })
	return func() tea.Msg {
		if !resources.start() {
			return lifecycleMsg{id: id, kind: "credentials", sessionID: sessionID, err: ctx.Err()}
		}
		defer resources.done()
		updated, err := s.Core.ChangeCredentials(ctx, snapshot, creds, backupDir)
		return lifecycleMsg{id: id, kind: "credentials", sessionID: sessionID, db: updated, credentials: creds.Clone(), err: err}
	}
}

func (m *Model) updateLifecycle(msg tea.Msg) (tea.Cmd, bool) {
	result, ok := msg.(lifecycleMsg)
	if !ok {
		return nil, false
	}
	defer result.credentials.Clear()
	l := m.lifecycle
	if l == nil || l.request != result.id || result.id != m.operation {
		m.discardDatabase(result.sessionID, result.db)
		return nil, true
	}
	m.cancelOperation()
	l.busy = false
	if result.err != nil {
		m.discardDatabase(result.sessionID, result.db)
		l.confirm = false
		var loss *vault.DataLossError
		if result.kind == "credentials" && errors.As(result.err, &loss) {
			if session := m.ws.Sessions[result.sessionID]; session != nil && session.Database() != nil && session.Database().Path == loss.Path && session.Database().Revision == loss.Revision && !session.ReadOnly && !session.Stale {
				m.dialog = &actionDialog{kind: "data-loss", title: "Confirm metadata loss", options: []string{"Cancel", "Change credentials and lose metadata"}, selected: 0, sessionID: result.sessionID, loss: loss, credentials: ptrCredentials(result.credentials), message: MetadataLossMessage(loss, "Credential rotation", "An encrypted backup with the old credentials will be created before saving.")}
				return nil, true
			}
		}
		l.err = "Operation failed. Check file access, credentials and backend support."
		switch {
		case errors.Is(result.err, session.ErrChanged):
			l.err = "Vault changed while reading. Close and reopen this view to retry."
		case errors.Is(result.err, session.ErrLocked):
			l.err = "Vault locked before the operation finished. Unlock and retry."
		case errors.Is(result.err, vault.ErrAlreadyExists):
			l.err = "That file already exists. Choose a new path."
		case errors.Is(result.err, vault.ErrExternalChanged):
			l.err = "Vault changed externally. Cancel and reload before retrying."
			if session := m.ws.Sessions[result.sessionID]; session != nil {
				session.Stale = true
			}
		case errors.Is(result.err, vault.ErrBackup):
			l.err = "Backup failed. Check the backup directory before retrying."
		case errors.Is(result.err, vault.ErrUnsupported):
			l.err = "This operation is not supported for this vault."
		case errors.Is(result.err, vault.ErrInvalidPath):
			l.err = "Check the parent folder and existing key-file path."
		}
		return nil, true
	}
	if result.kind == "info" {
		i := result.info
		l.lines = []string{
			"Name: " + safe(i.Name), "UUID: " + safe(i.UUID), "Cipher: " + safe(i.Cipher),
			"KDF: " + safe(i.KDF), fmt.Sprintf("Recycle bin: %t", i.RecycleBinEnabled),
			fmt.Sprintf("Groups: %d", i.GroupCount), fmt.Sprintf("Entries: %d", i.EntryCount),
			fmt.Sprintf("Expired: %d", i.ExpiredEntryCount),
		}
		return nil, true
	}
	if result.db == nil {
		l.err = "Backend returned no database."
		return nil, true
	}
	if result.kind == "create" {
		if !m.ws.CanOpen(result.db.Path) {
			result.db.Clear()
			l.err = "Vault created. Close a tab before opening it (maximum 9 tabs)."
			return nil, true
		}
		m.ws.Open(result.db)
		m.invalidateDataCaches()
		s := m.ws.ActiveSession()
		m.ws.SetCredentials(s.ID, result.credentials)
		s.ReadOnly, s.LastActivity = false, m.now()
		m.screen = browse
	} else {
		if !m.ws.ReplaceDatabase(result.sessionID, result.db) {
			m.discardDatabase(result.sessionID, result.db)
			m.clearLifecycle()
			return nil, true
		}
		m.invalidateDataCaches()
		m.ws.SetCredentials(result.sessionID, result.credentials)
		m.ws.Sessions[result.sessionID].LastActivity = m.now()
	}
	path := result.db.Path
	m.clearLifecycle()
	m.restoreGroup()
	m.normalize()
	if result.kind == "credentials" {
		m.setNotice("credentials changed · backup created", false)
		return m.clearClipboard(), true
	}
	m.setNotice("vault created · unlocked", false)
	if m.store != nil {
		store := m.store
		return func() tea.Msg {
			err := store.Remember(path)
			paths, loadErr := store.LoadRecent()
			if err != nil {
				return rememberedMsg{err}
			}
			return recentMsg{paths, loadErr}
		}, true
	}
	return nil, true
}

func ptrCredentials(c vault.Credentials) *vault.Credentials { copy := c.Clone(); return &copy }

// MetadataLossMessage describes the metadata that a confirmed save would remove.
func MetadataLossMessage(loss *vault.DataLossError, operation, backup string) []string {
	lines := []string{operation + " will remove unsupported XML metadata from this vault."}
	for _, field := range loss.Fields {
		lines = append(lines, "Unsupported metadata: "+field+".")
	}
	return append(lines, backup)
}

func (m *Model) rotateCredentialsWithLossConsent(sessionID string, creds vault.Credentials, loss *vault.DataLossError) tea.Cmd {
	s := m.ws.Sessions[sessionID]
	if s == nil || s.Database() == nil || s.Core == nil || !s.Core.CanChangeCredentialsAllowingMetadataLoss() || s.ReadOnly || s.Stale || loss == nil || s.Database().Path != loss.Path || s.Database().Revision != loss.Revision {
		creds.Clear()
		m.setNotice("vault changed · reload before saving", true)
		return nil
	}
	snapshot := s.Core.Snapshot()
	if snapshot == nil {
		creds.Clear()
		m.setNotice("vault changed · reload before saving", true)
		return nil
	}
	id := m.beginOperation(sessionID)
	ctx := m.operationContext()
	backupDir := m.settings.BackupDir
	resources := newJobResources(ctx, func() { snapshot.Clear(); creds.Clear() })
	if m.lifecycle == nil {
		m.lifecycle = &lifecycleState{kind: "credentials", sessionID: sessionID}
	}
	m.lifecycle.busy, m.lifecycle.request, m.lifecycle.err = true, id, ""
	return func() tea.Msg {
		if !resources.start() {
			return lifecycleMsg{id: id, kind: "credentials", sessionID: sessionID, err: ctx.Err()}
		}
		defer resources.done()
		updated, err := s.Core.ChangeCredentialsAllowingMetadataLoss(ctx, snapshot, creds, backupDir, loss.Operation)
		return lifecycleMsg{id: id, kind: "credentials", sessionID: sessionID, db: updated, credentials: creds.Clone(), err: err}
	}
}

func (m *Model) lifecycleKey(k tea.KeyMsg) tea.Cmd {
	l := m.lifecycle
	key := k.String()
	if key == "ctrl+c" {
		m.Close()
		return tea.Quit
	}
	if key == "L" && l.kind == "info" {
		m.clearLifecycle()
		return m.leaveEditor(func() tea.Cmd { return m.lockCurrent(true) })
	}
	if l.busy {
		return nil
	}
	if key == "esc" {
		if l.confirm {
			l.confirm = false
		} else {
			m.clearLifecycle()
		}
		return nil
	}
	if l.kind == "info" {
		switch key {
		case "q", "enter":
			m.clearLifecycle()
		case "up", "k":
			l.offset = max(0, l.offset-1)
		case "down", "j":
			l.offset++
		case "pgdown":
			l.offset += max(1, m.height-10)
		case "pgup":
			l.offset = max(0, l.offset-max(1, m.height-10))
		}
		return nil
	}
	if l.confirm {
		switch key {
		case "left", "right", "tab":
			l.proceed = !l.proceed
		case "enter":
			if l.proceed {
				return m.submitLifecycle()
			}
			l.confirm = false
		}
		return nil
	}
	inputs := lifecycleFocusOrder(l)
	actionFocus := len(lifecycleVisibleInputs(l))
	position := 0
	for i, index := range inputs {
		if index == l.focus {
			position = i
			break
		}
	}
	if orderedFocus(key, inputs, &l.focus, false) {
		return nil
	}
	switch key {
	case "enter":
		if l.focus == actionFocus {
			return m.submitLifecycle()
		}
		if l.focus == actionFocus+1 {
			m.clearLifecycle()
			return nil
		}
		if position < actionFocus {
			l.focus = inputs[position+1]
		}
	case "ctrl+s":
		return m.submitLifecycle()
	default:
		if l.focus < actionFocus {
			l.inputs[l.focus].update(k)
			l.err = ""
		}
	}
	return nil
}

func lifecycleVisibleInputs(l *lifecycleState) []int {
	if l != nil && l.kind == "create" {
		return []int{0, 1, 2}
	}
	return []int{0, 1}
}

func lifecycleFocusOrder(l *lifecycleState) []int {
	fields := lifecycleVisibleInputs(l)
	return append(fields, len(fields), len(fields)+1)
}

func (m *Model) lifecycleContent() (dialogrender.Options, []int) {
	l, c := m.lifecycle, m.colors()
	targets := map[int]int{}
	var actions []dialogAction
	actionFocus, actionBase := 0, 0
	title := map[string]string{"create": "New Vault", "credentials": "Change Password", "info": "Database Info"}[l.kind]
	dialogWidth := min(84, m.width-4)
	if l.kind == "create" || l.kind == "credentials" {
		dialogWidth = min(60, m.width-4)
	} else if l.kind == "info" {
		dialogWidth = min(64, m.width-4)
	}
	var body []string
	if s := m.ws.Sessions[l.sessionID]; s != nil {
		home, _ := os.UserHomeDir()
		path := renderVaultPath(s.Path, home, c.accent)
		if l.kind == "credentials" || l.kind == "info" {
			path = " " + path
			body = append(body, path)
		} else {
			body = append(body, path, "")
		}
	}
	if l.kind == "create" {
		body = append(body, c.secondary.Render(" Create KeePass-compatible KDBX vault"))
	}
	footer := "tab focus "
	if l.kind == "create" || l.kind == "credentials" {
		footer = ""
	}
	if l.kind == "info" {
		var wrapped []string
		for _, line := range l.lines {
			for _, part := range strings.Split(ansi.Wrap(safe(line), max(1, m.dialogInnerWidth(dialogWidth)-1), ""), "\n") {
				wrapped = append(wrapped, " "+part)
			}
		}
		capacity := m.lifecycleAvailableRows(dialogWidth, len(body), 0)
		start := min(l.offset, max(0, len(wrapped)-capacity))
		body = append(body, wrapped[start:min(len(wrapped), start+capacity)]...)
		footer = ""
	} else if l.confirm {
		body = append(body, "Change the credentials for this vault?", "An encrypted backup will retain the old credentials.", "")
		selected := 0
		if l.proceed {
			selected = 1
		}
		actions = []dialogAction{{"Cancel", "enter"}, {"Change Credentials", "enter"}}
		actionFocus = selected
		footer = ""
	} else {
		labels := []string{"New password", "Confirm password"}
		indices := []int{0, 1}
		secretStart := 0
		if l.kind == "create" {
			labels = []string{"New .kdbx path", "New password", "Confirm password"}
			indices = []int{0, 1, 2}
			secretStart = 1
		}
		var inputs []inputFieldView
		// Overlay rows have a two-cell border and one cell of body padding
		// on each side.
		actionWidth := m.dialogInnerWidth(dialogWidth)
		for position, index := range indices {
			field := inputFieldView{
				label: labels[position], value: &l.inputs[index],
				secret:  index == secretStart || index == secretStart+1,
				focused: index == l.focus, indent: 1,
			}
			inputs = append(inputs, field)
		}
		fields := m.dialogFields(inputs, actionWidth, true)
		actions = []dialogAction{{"Save", "ctrl+s"}, {"Cancel", "esc"}}
		actionBase, actionFocus = len(indices), l.focus-len(indices)
		capacity := max(2, m.lifecycleAvailableRows(dialogWidth, len(body), len(actions)))
		focusLine := min(l.focus, len(indices)-1)*3 + 2
		start := viewportOffset(focusLine, len(fields), capacity, l.offset)
		end := min(len(fields), start+capacity)
		for row := start; row < end; row++ {
			if row%3 != 0 {
				targets[len(body)+row-start] = indices[row/3]
			}
		}
		body = append(body, fields[start:end]...)
	}
	if l.busy {
		message := "Working…"
		if l.kind == "info" {
			message = " " + message
		}
		body = append(body, c.accent.Render(message))
	}
	opts := m.dialogOptions()
	opts.Mode, opts.Title, opts.Body, opts.StatusBar, opts.Width = dialogrender.Overlay, title, body, footer, dialogWidth
	opts.Error, opts.X, opts.Y = safe(l.err), -1, -1
	for i, row := range m.dialogActionRows(actions, actionFocus, m.dialogInnerWidth(dialogWidth)) {
		opts.Actions = append(opts.Actions, dialogrender.Action{Text: row, Target: actionBase + i, Focused: i == actionFocus})
	}
	rowTargets := make([]int, len(body))
	for i := range rowTargets {
		rowTargets[i] = -1
	}
	for row, target := range targets {
		rowTargets[row] = target
	}
	return opts, rowTargets
}

func (m *Model) lifecycleAvailableRows(width, prefix, actions int) int {
	opts := m.dialogOptions()
	opts.Mode, opts.Width, opts.Error = dialogrender.Overlay, width, safe(m.lifecycle.err)
	opts.Actions = make([]dialogrender.Action, actions)
	if m.lifecycle.busy {
		prefix++
	}
	return max(1, dialogrender.ContentCapacity(opts)-prefix)
}

func (m *Model) lifecycleLines() []string {
	opts, _ := m.lifecycleContent()
	opts.Backdrop = m.modalBackdrop()
	return dialogrender.Render(opts)
}

func renderVaultPath(path, home string, accent lipgloss.Style) string {
	return accent.Bold(true).Render(displayVaultPath(path, home))
}

func (m *Model) lifecyclePointer(msg tea.MouseMsg) tea.Cmd {
	if msg.Action == tea.MouseActionPress && m.lifecycle.kind == "info" {
		if msg.Button == tea.MouseButtonWheelDown {
			m.lifecycle.offset++
		}
		if msg.Button == tea.MouseButtonWheelUp {
			m.lifecycle.offset = max(0, m.lifecycle.offset-1)
		}
		return nil
	}
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft || m.lifecycle.busy {
		return nil
	}
	opts, rowTargets := m.lifecycleContent()
	target := dialogrender.HitTest(opts, msg.X, msg.Y, rowTargets).Target
	if target < 0 {
		return nil
	}
	if m.lifecycle.confirm {
		m.lifecycle.proceed = target == 1
		return m.lifecycleKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	m.lifecycle.focus = target
	if target >= len(lifecycleVisibleInputs(m.lifecycle)) {
		return m.lifecycleKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return nil
}

func (m *Model) canCreateVault() bool {
	return m.service.CanCreateVault() && !m.readOnly
}
