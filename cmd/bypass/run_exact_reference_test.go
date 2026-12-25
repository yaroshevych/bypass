package main

import (
	runpkg "bypass/internal/run"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRunSubstitutesExactReferenceSpelling(t *testing.T) {
	if os.Getenv("BYPASS_AUDIT_HELPER") == "1" {
		shell, err := filepath.EvalSymlinks("/bin/sh")
		if err != nil {
			t.Fatal(err)
		}
		if err := runCommand([]string{"--", shell, "-c", `test "$ONE" = encoded && test "$TWO" = plain`}, os.Stdout, os.Stderr); err != nil {
			t.Fatal(err)
		}
		return
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	path, err := runpkg.SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	server, err := runpkg.Listen(path, func(p *runpkg.Pending) {
		p.Reply(runpkg.Response{Values: map[string][]byte{"bypass://A#password": []byte("encoded"), "bypass://A": []byte("plain")}})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestRunSubstitutesExactReferenceSpelling$")
	cmd.Env = append(os.Environ(), "BYPASS_AUDIT_HELPER=1", "ONE=bypass://A#password", "TWO=bypass://A")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Errorf("different approved references were not mapped to their own results: %v %s", err, fmt.Sprint(out.String()))
	}
}
