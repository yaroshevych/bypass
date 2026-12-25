//go:build integration

package evals

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bypass/internal/vault"
	"bypass/internal/vaulttest"
)

func TestRunRestrictedReferencesAndNativeGroupsTmux(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRunVault(e)
	ctx := context.Background()
	creds := vault.Credentials{Password: []byte(fixturePassword)}
	defer creds.Clear()
	backend := vaulttest.NewBackend()
	db, err := backend.Open(ctx, e.realDB, creds)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(change vault.Change) {
		t.Helper()
		next, err := backend.Apply(ctx, db, creds, change, filepath.Join(e.root, "fixture-backups"))
		db.Clear()
		if err != nil {
			t.Fatal(err)
		}
		db = next
	}
	apply(vault.Change{Kind: vault.CreateGroup, GroupUUID: db.RootUUID, NewName: "Passwords"})
	var passwords string
	for _, g := range db.Groups {
		if g.ParentUUID == db.RootUUID && g.Name == "Passwords" {
			passwords = g.UUID
		}
	}
	if passwords == "" {
		t.Fatal("missing Passwords group")
	}
	apply(vault.Change{Kind: vault.CreateGroup, GroupUUID: passwords, NewName: "Work"})
	var work string
	for _, g := range db.Groups {
		if g.ParentUUID == passwords && g.Name == "Work" {
			work = g.UUID
		}
	}
	if work == "" {
		t.Fatal("missing Work group")
	}
	apply(vault.Change{Kind: vault.AddEntry, GroupUUID: work, Values: map[string]string{"Title": "Example"}, PasswordChanged: true, Password: []byte("synthetic-group-password")})
	db.Clear()
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	shell, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := func(ref string) (*exec.Cmd, *bytes.Buffer) {
		t.Helper()
		commandCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(commandCtx, appBinary, "run", "--timeout", "15s", "--", shell, "-c", `test "$RUN_SECRET" = "$EXPECTED" && printf approved`)
		cmd.Dir = e.pickerRoot
		cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "RUN_SECRET="+ref, "EXPECTED=synthetic-group-password")
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, &out
	}
	bad, badOut := launch("bypass://Seed%20Entry")
	if err := bad.Wait(); err == nil || !strings.Contains(badOut.String(), "invalid secret reference") {
		t.Fatalf("unsupported reference not rejected: %v: %s", err, e.redact(badOut.String()))
	}
	good, goodOut := launch("bypass://Passwords/Work/Example#Password")
	e.mustShow("REVIEW REQUEST")
	e.key("a")
	if err := good.Wait(); err != nil || goodOut.String() != "approved" {
		t.Fatalf("group reference failed: %v: %s", err, e.redact(goodOut.String()))
	}
}
