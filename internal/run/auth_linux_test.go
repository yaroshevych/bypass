//go:build linux

package run

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthenticateSameExecutablePeer(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "auth.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	client, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server := <-accepted
	defer server.Close()
	if err := authenticate(client.(*net.UnixConn)); err != nil {
		t.Fatalf("same-executable client rejected: %v", err)
	}
	if err := authenticate(server.(*net.UnixConn)); err != nil {
		t.Fatalf("same-executable server rejected: %v", err)
	}
}

func TestAuthenticatePeerExecutableChecks(t *testing.T) {
	self := func(int) (string, error) {
		return os.Executable()
	}
	t.Run("hash mismatch", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "other-binary")
		if err := os.WriteFile(other, []byte("not the running executable"), 0600); err != nil {
			t.Fatal(err)
		}
		err := verifyPeer(uint32(os.Getuid()), os.Getpid(), func(int) (string, error) { return other, nil })
		if err == nil || !strings.Contains(err.Error(), "IPC executable mismatch") {
			t.Fatalf("mismatch error = %v", err)
		}
	})
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"missing", os.ErrNotExist},
		{"unreadable", os.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyPeer(uint32(os.Getuid()), os.Getpid(), func(int) (string, error) { return "", tc.err })
			if err == nil || !strings.Contains(err.Error(), "cannot identify IPC peer") {
				t.Fatalf("missing executable error = %v", err)
			}
		})
	}
	t.Run("empty path", func(t *testing.T) {
		err := verifyPeer(uint32(os.Getuid()), os.Getpid(), func(int) (string, error) { return "", nil })
		if err == nil || !strings.Contains(err.Error(), "cannot identify IPC peer") {
			t.Fatalf("empty executable error = %v", err)
		}
	})
	t.Run("uid mismatch", func(t *testing.T) {
		err := verifyPeer(uint32(os.Getuid()+1), os.Getpid(), self)
		if err == nil || !strings.Contains(err.Error(), "IPC peer UID mismatch") {
			t.Fatalf("UID mismatch error = %v", err)
		}
	})
	t.Run("proc readlink error", func(t *testing.T) {
		if _, err := procExecutable(-1); err == nil {
			t.Fatal("invalid PID resolved an executable")
		}
	})
}

func TestAuthenticatePeerExecutableSelfPath(t *testing.T) {
	path, err := procExecutable(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyPeer(uint32(os.Getuid()), os.Getpid(), func(int) (string, error) { return path, nil }); err != nil {
		t.Fatalf("resolved self executable rejected: %v", err)
	}
}
