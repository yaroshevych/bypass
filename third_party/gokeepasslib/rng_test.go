package gokeepasslib

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"
)

var errInjectedRandom = errors.New("injected random failure")

func injectRandomFailure(t *testing.T, failAt int) {
	t.Helper()
	old := randRead
	calls := 0
	randRead = func(p []byte) (int, error) {
		if calls == failAt {
			return 0, errInjectedRandom
		}
		calls++
		for i := range p {
			p[i] = byte(i + 1)
		}
		return len(p), nil
	}
	t.Cleanup(func() { randRead = old })
}

func injectShortRandomRead(t *testing.T) {
	t.Helper()
	old := randRead
	randRead = func(p []byte) (int, error) {
		if len(p) == 0 {
			return 0, nil
		}
		return len(p) - 1, nil
	}
	t.Cleanup(func() { randRead = old })
}

func TestRandomReadFailuresPropagate(t *testing.T) {
	t.Run("KDBX3 file headers", func(t *testing.T) {
		for failAt := 0; failAt < 5; failAt++ {
			t.Run(fmt.Sprintf("call %d", failAt), func(t *testing.T) {
				injectRandomFailure(t, failAt)
				if _, err := NewKDBX3FileHeaders(); !errors.Is(err, errInjectedRandom) {
					t.Fatalf("error = %v, want injected random failure", err)
				}
			})
		}
	})
	t.Run("KDBX4 file headers", func(t *testing.T) {
		for failAt := 0; failAt < 3; failAt++ {
			t.Run(fmt.Sprintf("call %d", failAt), func(t *testing.T) {
				injectRandomFailure(t, failAt)
				if _, err := NewKDBX4FileHeaders(); !errors.Is(err, errInjectedRandom) {
					t.Fatalf("error = %v, want injected random failure", err)
				}
			})
		}
	})
	t.Run("inner header", func(t *testing.T) {
		injectRandomFailure(t, 0)
		content := &DBContent{}
		if err := withDBContentKDBX4InnerHeader(content); !errors.Is(err, errInjectedRandom) {
			t.Fatalf("error = %v, want injected random failure", err)
		}
		if content.InnerHeader != nil {
			t.Fatal("failed inner header generation stored a key")
		}
	})
	t.Run("UUID", func(t *testing.T) {
		injectRandomFailure(t, 0)
		if uuid, err := NewUUID(); !errors.Is(err, errInjectedRandom) || !uuid.IsZero() {
			t.Fatalf("UUID = %x, error = %v, want injected random failure", uuid, err)
		}
	})
	t.Run("constructors", func(t *testing.T) {
		checks := []struct {
			name string
			run  func() error
		}{
			{"KDBX3 header", func() error { _, err := NewKDBX3Header(); return err }},
			{"KDBX4.0 header", func() error { _, err := NewKDBX40Header(); return err }},
			{"KDBX4.1 header", func() error { _, err := NewKDBX41Header(); return err }},
			{"content", func() error { _, err := NewContent(); return err }},
			{"root data", func() error { _, err := NewRootData(); return err }},
			{"entry", func() error { _, err := NewEntry(); return err }},
			{"group", func() error { _, err := NewGroup(); return err }},
			{"database", func() error { _, err := NewDatabase(); return err }},
			{"database KDBX4.1", func() error { _, err := NewDatabase(WithDatabaseKDBXVersion41()); return err }},
		}
		for _, check := range checks {
			t.Run(check.name, func(t *testing.T) {
				injectRandomFailure(t, 0)
				if err := check.run(); !errors.Is(err, errInjectedRandom) {
					t.Fatalf("error = %v, want injected random failure", err)
				}
			})
		}
	})
	t.Run("database options", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			calls int
			run   func() error
		}{
			{"KDBX3", 7, func() error { _, err := NewDatabase(WithDatabaseKDBXVersion3()); return err }},
			{"KDBX4.0", 6, func() error { _, err := NewDatabase(WithDatabaseKDBXVersion40()); return err }},
			{"KDBX4.1", 6, func() error { _, err := NewDatabase(WithDatabaseKDBXVersion41()); return err }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for failAt := 0; failAt < tc.calls; failAt++ {
					t.Run(fmt.Sprintf("call %d", failAt), func(t *testing.T) {
						injectRandomFailure(t, failAt)
						if err := tc.run(); !errors.Is(err, errInjectedRandom) {
							t.Fatalf("error = %v, want injected random failure", err)
						}
					})
				}
			})
		}
	})
	t.Run("short read", func(t *testing.T) {
		injectShortRandomRead(t)
		if _, err := NewUUID(); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("short read error = %v, want unexpected EOF", err)
		}
	})
	t.Run("clone", func(t *testing.T) {
		entry := mustNewEntry()
		group := mustNewGroup()
		injectRandomFailure(t, 0)
		if _, err := entry.Clone(); !errors.Is(err, errInjectedRandom) {
			t.Fatalf("entry clone error = %v, want injected random failure", err)
		}
		if _, err := group.Clone(); !errors.Is(err, errInjectedRandom) {
			t.Fatalf("group clone error = %v, want injected random failure", err)
		}
	})
}

func TestRandomGenerationProducesNonZeroValues(t *testing.T) {
	h3, err := NewKDBX3FileHeaders()
	if err != nil {
		t.Fatal(err)
	}
	h4, err := NewKDBX4FileHeaders()
	if err != nil {
		t.Fatal(err)
	}
	content := &DBContent{}
	if err := withDBContentKDBX4InnerHeader(content); err != nil {
		t.Fatal(err)
	}
	first, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	if first.IsZero() || second.IsZero() || first == second {
		t.Fatalf("generated UUIDs = %x, %x; want non-zero distinct values", first, second)
	}
	for name, value := range map[string][]byte{
		"KDBX3 master seed":      h3.MasterSeed,
		"KDBX3 transform seed":   h3.TransformSeed,
		"KDBX3 encryption IV":    h3.EncryptionIV,
		"KDBX3 stream key":       h3.ProtectedStreamKey,
		"KDBX3 stream start":     h3.StreamStartBytes,
		"KDBX4 master seed":      h4.MasterSeed,
		"KDBX4 encryption IV":    h4.EncryptionIV,
		"KDBX4 salt":             h4.KdfParameters.Salt[:],
		"KDBX4 inner stream key": content.InnerHeader.InnerRandomStreamKey,
	} {
		if len(value) == 0 || bytes.Equal(value, make([]byte, len(value))) {
			t.Errorf("%s = %x, want non-zero bytes", name, value)
		}
	}
	if bytes.Equal(h3.MasterSeed, h3.TransformSeed) || bytes.Equal(h4.MasterSeed, h4.EncryptionIV) {
		t.Fatal("generated header fields are not distinct")
	}
}
