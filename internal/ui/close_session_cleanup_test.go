package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	runpkg "bypass/internal/run"
)

func TestCloseLastViewClearsQueuedRunReply(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "run.sock")
	incoming := make(chan *runpkg.Pending, 1)
	server, err := runpkg.Listen(socket, func(p *runpkg.Pending) { incoming <- p })
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientErr := make(chan error, 1)
	go func() {
		_, err := runpkg.Exchange(ctx, socket, runpkg.Request{Command: []string{"test"}, References: []string{"ref"}})
		clientErr <- err
	}()
	var p *runpkg.Pending
	select {
	case p = <-incoming:
	case <-time.After(time.Second):
		t.Fatal("run request did not arrive")
	}

	m := New(Options{})
	defer m.Close()
	db := fixture("/tmp/close-last-view.kdbx")
	m.ws.Open(db)
	m.normalize()
	session := m.ws.ActiveSession()
	targets := []runTarget{{ref: "ref", session: session.ID, entry: "a", field: "Password", database: db}}
	secrets := newSecretValues(p.Context)
	secrets.Put("ref", []byte("queued-secret"))
	cmd, handled := m.updateRun(runResult{pending: p, targets: targets, secrets: secrets, mode: "a"})
	if !handled || cmd == nil {
		t.Fatal("queued reply was not scheduled")
	}
	if len(m.runs.replies) != 1 {
		t.Fatalf("queued replies = %d, want 1", len(m.runs.replies))
	}
	var owned *secretValues
	for pending := range m.runs.replies {
		owned = pending
	}
	m.searchCache = &entrySearchCache{db: db}
	m.detailSession = session.ID
	m.revealEntry, m.revealField, m.revealSession = "a", "Password", session.ID

	m.key(key(keyCloseView))
	if len(m.ws.Views) != 0 || len(m.ws.Sessions) != 0 {
		t.Fatal("closing last view left the vault open")
	}
	if len(m.runs.replies) != 0 {
		t.Fatal("closing last view retained queued run replies")
	}
	if values := owned.Take(); values != nil {
		t.Fatal("closing last view retained queued reply values")
	}
	if m.searchCache != nil || m.detailSession != "" || m.revealSession != "" || m.revealEntry != "" {
		t.Fatal("closing last view retained session-scoped UI state")
	}

	done := make(chan runReplyResult, 1)
	go func() { done <- cmd().(runReplyResult) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("queued reply did not finish after close")
	}
	select {
	case err := <-clientErr:
		if err == nil || !strings.Contains(err.Error(), "vault locked or request canceled before secrets were delivered") {
			t.Fatalf("queued reply error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued reply did not report an error")
	}
}

func TestCloseClearsQueuedRunReplyBuffers(t *testing.T) {
	m := New(Options{})
	owned := newSecretValues(context.Background())
	owned.Put("ref", []byte("queued-secret"))
	target := runTarget{ref: "ref", session: "session", entry: "entry", field: "Password"}
	grant := runSessionGrant{session: "session", identity: "digest", entry: "entry", field: "Password"}
	m.runs = &runState{
		replies: map[*secretValues][]runTarget{owned: {target}},
		grants:  map[runSessionGrant]string{grant: "agent"},
	}
	m.Close()
	if len(m.runs.grants) != 0 || len(m.runs.replies) != 0 {
		t.Fatal("Close retained queued replies or grants")
	}
	if values := owned.Take(); values != nil {
		t.Fatal("Close retained queued reply values")
	}
}

func TestCloseSharedViewPreservesSessionAndQueuedRunReply(t *testing.T) {
	m := New(Options{})
	defer m.Close()
	db := fixture("/tmp/close-shared-view.kdbx")
	m.ws.Open(db)
	session := m.ws.ActiveSession()
	m.ws.Duplicate()
	if len(m.ws.Views) != 2 {
		t.Fatalf("views = %d, want 2", len(m.ws.Views))
	}
	owned := newSecretValues(context.Background())
	owned.Put("ref", []byte("keep-secret"))
	defer owned.Clear()
	target := runTarget{ref: "ref", session: session.ID, entry: "a", field: "Password", database: db}
	grant := runSessionGrant{session.ID, "digest", "a", "Password"}
	m.runs = &runState{
		replies: map[*secretValues][]runTarget{owned: {target}},
		grants:  map[runSessionGrant]string{grant: "agent"},
	}

	m.key(key(keyCloseView))
	if len(m.ws.Views) != 1 || m.ws.Sessions[session.ID] != session || session.Database() != db {
		t.Fatal("closing one shared view removed or locked the session")
	}
	if len(m.runs.replies) != 1 || len(m.runs.grants) != 1 {
		t.Fatal("closing one shared view cleared queued replies or grants")
	}
	if values := owned.Take(); len(values["ref"]) == 0 || string(values["ref"]) != "keep-secret" {
		t.Fatal("closing one shared view cleared the queued reply buffer")
	}
}

func TestPaletteCloseVaultCleansSessionAndPIN(t *testing.T) {
	m := New(Options{})
	defer m.Close()
	db := fixture("/tmp/palette-close-vault.kdbx")
	m.ws.Open(db)
	session := m.ws.ActiveSession()
	if err := m.gate.Configure([]byte("2468")); err != nil {
		t.Fatal(err)
	}
	m.pinInput.set("12")
	m.pinError = "bad pin"
	m.pinFullLock = true
	owned := newSecretValues(context.Background())
	owned.Put("ref", []byte("queued-secret"))
	target := runTarget{ref: "ref", session: session.ID, entry: "a", field: "Password", database: db}
	grant := runSessionGrant{session.ID, "digest", "a", "Password"}
	m.runs = &runState{
		replies: map[*secretValues][]runTarget{owned: {target}},
		grants:  map[runSessionGrant]string{grant: "agent"},
	}
	m.searchCache = &entrySearchCache{db: db}

	m.openPalette("actions")
	found := false
	for i, choice := range m.paletteChoices() {
		if choice.id == "close-vault" {
			m.palette.selected = i
			found = true
			break
		}
	}
	if !found {
		t.Fatal("close-vault palette command missing")
	}
	if cmd := m.executePalette(); cmd == nil {
		t.Fatal("palette close-vault did not return clipboard cleanup")
	}
	if len(m.ws.Views) != 0 || len(m.ws.Sessions) != 0 {
		t.Fatal("palette close-vault left the vault open")
	}
	if len(m.runs.replies) != 0 || len(m.runs.grants) != 0 {
		t.Fatal("palette close-vault retained queued replies or grants")
	}
	if values := owned.Take(); values != nil {
		t.Fatal("palette close-vault retained queued reply values")
	}
	if m.searchCache != nil {
		t.Fatal("palette close-vault retained the search cache")
	}
	if m.gate.Configured() || m.gate.Protected() || m.pinInput.value() != "" || m.pinError != "" || m.pinFullLock {
		t.Fatal("palette close-vault retained PIN state")
	}
}
