package ui

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"bypass/internal/clipboard"
	"bypass/internal/vault"
)

type observedClipboard struct {
	value          []byte
	writes         int
	reads          int
	readErr        error
	writeErr       error
	writeThenError bool
}

func (c *observedClipboard) Read(context.Context) ([]byte, error) {
	c.reads++
	if c.readErr != nil {
		return nil, c.readErr
	}
	return bytes.Clone(c.value), nil
}
func (c *observedClipboard) Write(_ context.Context, value []byte) error {
	c.writes++
	if c.writeErr != nil && !c.writeThenError {
		return c.writeErr
	}
	c.value = bytes.Clone(value)
	return c.writeErr
}

func TestPasswordCopyResolvesThroughManagedClipboard(t *testing.T) {
	m, _ := operationModel(t)
	driver := &observedClipboard{}
	m.clipboard = clipboard.New(driver)

	cmd := m.copyField("Password")
	if cmd == nil {
		t.Fatal("password field was not resolved")
	}
	_, expiryCmd := m.Update(cmd())
	if expiryCmd == nil || m.clipboardExpires.IsZero() {
		t.Fatal("password copy did not schedule clipboard expiry")
	}
	if m.notice != "password copied" || driver.writes != 1 || string(driver.value) != "RESOLVED-SECRET" {
		t.Fatal("password was not copied through the managed clipboard")
	}

	_, clearCmd := m.Update(clipboardExpiryMsg{id: m.clipGeneration, now: m.clipboardExpires})
	if clearCmd == nil {
		t.Fatal("clipboard expiry did not clear the owned value")
	}
	m.Update(clearCmd())
	if driver.writes != 2 || len(driver.value) != 0 {
		t.Fatal("owned clipboard value was not cleared at expiry")
	}
}

func TestPasswordCopyDoesNotFallBackWhenResolutionFails(t *testing.T) {
	m, backend := operationModel(t)
	backend.failure = vault.ErrWrite
	driver := &observedClipboard{}
	m.clipboard = clipboard.New(driver)

	cmd := m.copyField("Password")
	if cmd == nil {
		t.Fatal("password resolution was not attempted")
	}
	m.Update(cmd())
	if m.notice != "field unavailable · reload if vault changed" || driver.writes != 0 {
		t.Fatal("failed password resolution wrote to the clipboard")
	}
}

func TestSupersededPasswordCopyStillExpiresAfterNextCopyFails(t *testing.T) {
	m, backend := operationModel(t)
	driver := &observedClipboard{}
	m.clipboard = clipboard.New(driver)
	// The driver finished, but the event loop receives a second key first.
	first := m.copyField("Password")().(copiedMsg)
	if first.err != nil || len(driver.value) == 0 {
		t.Fatal("first write did not complete")
	}
	backend.failure = vault.ErrWrite
	second := m.copyField("Password")
	_, timer := m.Update(first)
	m.Update(second())
	if timer == nil {
		t.Fatal("superseded write lost its cleanup timer")
	}
	_, clearCmd := m.Update(clipboardExpiryMsg{id: first.id, now: first.expires})
	if clearCmd == nil {
		t.Fatal("old timer did not check clipboard ownership")
	}
	m.Update(clearCmd())
	if len(driver.value) != 0 {
		t.Fatal("owned clipboard survived expiry")
	}
}

func TestAmbiguousCopyErrorSchedulesClipboardCleanup(t *testing.T) {
	m, _ := operationModel(t)
	driver := &observedClipboard{writeErr: errors.New("write timed out"), writeThenError: true, readErr: errors.New("read timed out")}
	m.clipboard = clipboard.New(driver)
	cmd := m.copyValue([]byte("attempted secret"), "Password")
	msg := cmd().(copiedMsg)
	_, timer := m.Update(msg)
	if timer == nil || m.clipboardExpires.IsZero() {
		t.Fatal("ambiguous failed write did not schedule cleanup")
	}
	if m.notice != "copy may have succeeded · clear clipboard manually if needed" {
		t.Fatalf("ambiguous copy notice = %q", m.notice)
	}
	driver.readErr = nil
	_, clearCmd := m.Update(clipboardExpiryMsg{id: m.clipGeneration, now: m.clipboardExpires})
	if clearCmd == nil {
		t.Fatal("ambiguous copy expiry did not check clipboard ownership")
	}
	m.Update(clearCmd())
	if len(driver.value) != 0 {
		t.Fatal("ambiguous attempted copy survived scheduled cleanup")
	}
}

func TestStaleAmbiguousCopyStillSchedulesClipboardCleanup(t *testing.T) {
	m, _ := operationModel(t)
	driver := &observedClipboard{writeErr: errors.New("write timed out"), writeThenError: true, readErr: errors.New("read timed out")}
	m.clipboard = clipboard.New(driver)
	msg := m.copyValue([]byte("attempted secret"), "Password")().(copiedMsg)
	m.clipGeneration++
	_, timer := m.Update(msg)
	if timer == nil {
		t.Fatal("stale ambiguous write did not schedule cleanup")
	}
	driver.readErr = nil
	_, clearCmd := m.Update(clipboardExpiryMsg{id: msg.id, now: msg.expires})
	if clearCmd == nil {
		t.Fatal("stale ambiguous expiry did not check clipboard ownership")
	}
	m.Update(clearCmd())
	if len(driver.value) != 0 {
		t.Fatal("stale ambiguous attempted copy survived cleanup")
	}
}
