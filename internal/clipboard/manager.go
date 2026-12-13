package clipboard

import (
	wipebuf "bypass/internal/secret"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

// ErrUnverifiedCopy marks a failed write whose immediate read also failed.
// The clipboard may contain the attempted value despite the write error.
var ErrUnverifiedCopy = errors.New("clipboard write may have succeeded")

// Manager tracks only clipboard contents written by this application. It never
// clears a value that differs from its last successful copy.
type Manager struct {
	mu        sync.Mutex
	driver    Driver
	owned     []byte
	uncertain [][32]byte
	hasOwned  bool
	expires   time.Time
}

func New(driver Driver) *Manager { return &Manager{driver: driver} }

// HasCleanup reports whether the driver can safely clear a copied value.
func (m *Manager) HasCleanup() bool {
	if m == nil || m.driver == nil {
		return false
	}
	if d, ok := m.driver.(interface{ NoCleanup() bool }); ok && d.NoCleanup() {
		return false
	}
	return true
}

// Forget drops ownership without reading or changing the system clipboard.
func (m *Manager) Forget() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropOwned()
}

func (m *Manager) Copy(ctx context.Context, value []byte, now time.Time, timeout time.Duration) error {
	return m.copy(ctx, value, now, timeout, false)
}

// CopySensitive requests that the driver mark the value as sensitive when it
// supports that capability. Drivers without an explicit sensitive-write API
// retain their legacy behavior.
func (m *Manager) CopySensitive(ctx context.Context, value []byte, now time.Time, timeout time.Duration) error {
	return m.copy(ctx, value, now, timeout, true)
}

func (m *Manager) copy(ctx context.Context, value []byte, now time.Time, timeout time.Duration, sensitive bool) error {
	if m == nil {
		return ErrUnavailable
	}
	if timeout <= 0 {
		return errors.New("clipboard timeout must be positive")
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if sensitive && !CanCopySensitive(m.driver) {
		return ErrSensitiveUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := contextError(ctx); err != nil {
		return err
	}
	if m.driver == nil {
		m.dropOwned()
		return ErrUnavailable
	}
	owned := bytes.Clone(value)
	toWrite := bytes.Clone(owned)
	var err error
	if sensitive {
		if writer, ok := m.driver.(interface {
			WriteSensitive(context.Context, []byte) error
		}); ok {
			err = writer.WriteSensitive(ctx, toWrite)
		} else {
			err = m.driver.Write(ctx, toWrite)
		}
	} else {
		err = m.driver.Write(ctx, toWrite)
	}
	if err != nil {
		matched, cleanupErr := m.clearIfMatchesAfterWriteError(owned)
		wipebuf.Wipe(toWrite)
		if matched {
			if cleanupErr == nil {
				m.dropOwned()
			} else {
				// The failed write left our attempted value on the clipboard and
				// the conditional clear also failed. Retain it for cleanup.
				m.dropOwned()
				m.owned = bytes.Clone(owned)
				m.hasOwned = true
				if m.expires.IsZero() || now.Add(timeout).Before(m.expires) {
					m.expires = now.Add(timeout)
				}
			}
		} else if cleanupErr != nil {
			// The write may have succeeded, but verification was unavailable.
			// Keep both this candidate and any earlier owned value so lock or
			// expiry can clear whichever value is still present.
			if m.HasCleanup() {
				m.rememberUncertain(owned)
				m.hasOwned = true
				if m.expires.IsZero() || now.Add(timeout).Before(m.expires) {
					m.expires = now.Add(timeout)
				}
			}
			wipebuf.Wipe(owned)
			return errors.Join(err, ErrUnverifiedCopy)
		}
		wipebuf.Wipe(owned)
		if matched && cleanupErr != nil {
			return errors.Join(err, ErrUnverifiedCopy)
		}
		return err
	}
	wipebuf.Wipe(toWrite)
	m.dropOwned()
	m.owned = owned
	m.hasOwned = true
	m.expires = now.Add(timeout)
	return nil
}

// Clear clears clipboard contents only if they still match this manager's last
// copy. Ownership state is dropped even if reading or writing the clipboard
// fails, so a later cleanup cannot unexpectedly clear unrelated data.
func (m *Manager) Clear(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clearLocked(ctx)
}

// Expire conditionally clears an owned clipboard value once its timeout has
// elapsed. The returned bool reports whether an owned value had expired.
func (m *Manager) Expire(ctx context.Context, now time.Time) (bool, error) {
	if m == nil {
		return false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasOwned || now.Before(m.expires) {
		return false, nil
	}
	return true, m.clearLocked(ctx)
}

func (m *Manager) clearLocked(ctx context.Context) error {
	defer m.dropOwned()
	if !m.hasOwned {
		return nil
	}
	if d, ok := m.driver.(interface{ NoCleanup() bool }); ok && d.NoCleanup() {
		return nil
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if m.driver == nil {
		return ErrUnavailable
	}
	current, err := m.driver.Read(ctx)
	if err != nil {
		return err
	}
	defer wipebuf.Wipe(current)
	if !m.matchesOwned(current) {
		return nil
	}
	return m.driver.Write(ctx, nil)
}

func (m *Manager) clearIfMatchesAfterWriteError(value []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	current, err := m.driver.Read(ctx)
	if err != nil {
		return false, err
	}
	defer wipebuf.Wipe(current)
	if !bytes.Equal(current, value) {
		return false, nil
	}
	return true, m.driver.Write(ctx, nil)
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func (m *Manager) dropOwned() {
	wipebuf.Wipe(m.owned)
	clear(m.uncertain)
	m.uncertain = nil
	m.owned = nil
	m.hasOwned = false
	m.expires = time.Time{}
}

func (m *Manager) matchesOwned(current []byte) bool {
	if m.owned != nil && bytes.Equal(current, m.owned) {
		return true
	}
	digest := sha256.Sum256(current)
	for _, value := range m.uncertain {
		if digest == value {
			return true
		}
	}
	return false
}

func (m *Manager) rememberUncertain(value []byte) {
	digest := sha256.Sum256(value)
	for _, prior := range m.uncertain {
		if prior == digest {
			return
		}
	}
	const maxUncertainCopies = 16
	if len(m.uncertain) == maxUncertainCopies {
		copy(m.uncertain, m.uncertain[1:])
		m.uncertain = m.uncertain[:maxUncertainCopies-1]
	}
	m.uncertain = append(m.uncertain, digest)
}
