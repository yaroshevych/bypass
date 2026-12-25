//go:build integration

package evals

import (
	"bypass/internal/vault"
	"bypass/internal/vaulttest"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run references use a restricted ASCII syntax, so give the fixture a supported title.
func createRunVault(e *evalSession) {
	e.t.Helper()
	createRealVault(e)
	creds := vault.Credentials{Password: []byte(fixturePassword)}
	defer creds.Clear()
	backend := vaulttest.NewBackend()
	db, err := backend.Open(context.Background(), e.realDB, creds)
	if err != nil {
		e.t.Fatal(err)
	}
	updated, err := backend.Apply(context.Background(), db, creds, vault.Change{Kind: vault.EditEntry, EntryUUID: db.Entries[0].UUID, Values: map[string]string{"Title": "SeedEntry"}}, filepath.Join(e.root, "fixture-backups"))
	db.Clear()
	if err != nil {
		e.t.Fatal(err)
	}
	updated.Clear()
}

func TestSecondSessionWarnsApprovalsUnavailable(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	e.start()
	e.tmux("new-window", "-t", "eval", "-n", "second", "-c", e.pickerRoot, filepath.Join(e.root, "launch.sh"))
	e.mustShow("APPROVALS UNAVAILABLE", "Another Bypass session", "close that session and restart", "this one", "Close")
	e.key("Enter")
	e.waitFor("warning closes", func() bool { return !strings.Contains(e.capture(), "APPROVALS UNAVAILABLE") })
	e.mustShow("VAULTS")
}

func TestRunApprovalAndDenialTmux(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRunVault(e)
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	// /bin/sh is commonly a symlink on Linux; use a physical executable path.
	shell, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := func() (*exec.Cmd, *bytes.Buffer) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, appBinary, "run", "--timeout", "15s", "--", shell, "-c", `test "$RUN_SECRET" = "$EXPECTED" && printf approved`)
		cmd.Dir = e.pickerRoot
		cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "RUN_SECRET=bypass://SeedEntry", "EXPECTED="+fixtureEntryPassword)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, &out
	}
	cmd, out := launch()
	e.mustShow("secret request pending")
	e.mustShow("REVIEW REQUEST", "Close")
	// Enter must close the dialog without granting access.
	e.key("Enter")
	e.waitFor("review closes", func() bool { return !strings.Contains(e.capture(), "REVIEW REQUEST") })
	e.key("S")
	e.mustShow("Deny all")
	e.key("Enter")
	e.mustShow("REVIEW REQUEST")
	e.key("a")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("approved run failed: %v: %s", err, e.redact(out.String()))
	}
	if out.String() != "approved" {
		t.Fatal("child did not confirm injected secret")
	}
	e.waitFor("return to vault", func() bool {
		return !strings.Contains(e.capture(), "REVIEW REQUEST")
	})
	cmd, out = launch()
	e.mustShow("secret request pending")
	e.mustShow("REVIEW REQUEST")
	e.key("d")
	e.waitFor("denial closes review request", func() bool {
		screen := e.capture()
		return !strings.Contains(screen, "REVIEW REQUEST") && !strings.Contains(screen, "Deny all")
	})
	if err := cmd.Wait(); err == nil {
		t.Fatal("denied child ran")
	}
	if !strings.Contains(out.String(), "denied") {
		t.Fatalf("unexpected denial: %s", e.redact(out.String()))
	}
	first, firstOut := launch()
	e.mustShow("REVIEW REQUEST")
	second, secondOut := launch()
	e.mustShow("Back")
	e.key("Escape")
	e.waitFor("two requests", func() bool { return strings.Count(e.capture(), "SeedEntry Password") >= 2 })
	e.key("Down")
	e.key("Enter")
	e.mustShow("REVIEW REQUEST")
	e.key("d")
	if err := second.Wait(); err == nil || !strings.Contains(secondOut.String(), "denied") {
		t.Fatal("could not deny second request before first")
	}
	e.key("Enter")
	e.mustShow("REVIEW REQUEST")
	e.key("a")
	if err := first.Wait(); err != nil || firstOut.String() != "approved" {
		t.Fatalf("first queued request failed: %v: %s", err, e.redact(firstOut.String()))
	}

}

func TestRunIdentityGrantAndTimeoutTmux(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRunVault(e)
	if err := os.Symlink(appBinary, filepath.Join(e.pickerRoot, "bypass")); err != nil {
		t.Fatal(err)
	}
	e.startAppWithBinary("./bypass", e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	executable, err := exec.LookPath("printenv")
	if err != nil {
		t.Fatal(err)
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(e.root, "run-client")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appBinary, filepath.Join(directory, "bypass")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appBinary, filepath.Join(e.root, "bypass")); err != nil {
		t.Fatal(err)
	}
	identity := "repeat-" + strings.Repeat("d4", 16)
	e.secrets = append(e.secrets, identity)
	launch := func(timeout string) (*exec.Cmd, *bytes.Buffer) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `exec ./bypass run --timeout "$1" -- "$2" RUN_SECRET`, "bypass-test", timeout, executable)
		cmd.Dir = directory
		cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "RUN_SECRET=bypass://SeedEntry", "BYPASS_IDENTITY="+identity)
		out := new(bytes.Buffer)
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, out
	}
	cmd, out := launch("15s")
	e.mustShow("secret request pending")
	e.mustShow("REVIEW REQUEST")
	e.mustShow("Approve for this session")
	e.key("s")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("persistent approval failed: %v: %s", err, e.redact(out.String()))
	}
	if strings.TrimSpace(out.String()) != fixtureEntryPassword {
		t.Fatal("persistent approval did not deliver field")
	}
	cmd, out = launch("5s")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("saved grant did not authorize repeat request: %v: %s screen=%s", err, e.redact(out.String()), e.capture())
	}
	if strings.TrimSpace(out.String()) != fixtureEntryPassword {
		t.Fatal("repeat request did not deliver field")
	}
	directory = e.root
	cmd, out = launch("5s")
	if err := cmd.Wait(); err != nil || strings.TrimSpace(out.String()) != fixtureEntryPassword {
		t.Fatal("identity grant did not apply in another directory")
	}
	identity = "other-" + strings.Repeat("e5", 16)
	e.secrets = append(e.secrets, identity)
	cmd, out = launch("300ms")
	if err := cmd.Wait(); err == nil {
		t.Fatal("different identity inherited the grant")
	}
	if !strings.Contains(out.String(), "timed out") {
		t.Fatalf("expected timeout: %s", e.redact(out.String()))
	}
	directory = e.pickerRoot
	identity = "repeat-" + strings.Repeat("d4", 16)
	e.key("S")
	e.mustShow("No pending requests")
	e.key("r")
	e.mustShow("SESSION SECRET PERMISSIONS", "Clear all", "Close")
	// Close is selected by default, so Enter keeps the session permission.
	e.key("Enter")
	e.waitFor("reset canceled", func() bool { return !strings.Contains(e.capture(), "SESSION SECRET PERMISSIONS") })
	cmd, out = launch("5s")
	if err := cmd.Wait(); err != nil || strings.TrimSpace(out.String()) != fixtureEntryPassword {
		t.Fatal("canceling reset revoked a saved permission")
	}
	e.mustShow("No pending requests")
	e.key("r")
	e.mustShow("SESSION SECRET PERMISSIONS")
	e.key("c")
	e.mustShow("No session permissions")
	e.key("Escape")
	cmd, out = launch("500ms")
	if err := cmd.Wait(); err == nil {
		t.Fatal("revoked permission still authorized a request")
	}
	if !strings.Contains(out.String(), "timed out") {
		t.Fatalf("revoked request: %s", e.redact(out.String()))
	}

}

func TestRunMultiVaultSelectionTmux(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRunVault(e)
	encrypted, err := os.ReadFile(e.realDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.db2, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	e.openPath(e.db2)
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	e.mustActiveVault("second.kdbx")
	e.key("[")
	e.mustActiveVault("seed-vault.kdbx")
	e.key("]")
	e.mustActiveVault("second.kdbx")
	shell, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := func(refs []string) (*exec.Cmd, *bytes.Buffer) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, appBinary, "run", "--timeout", "15s", "--", shell, "-c", `test "$ONE" = "$EXPECTED" && test "$TWO" = "$EXPECTED" && printf approved`)
		cmd.Dir = e.pickerRoot
		cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "EXPECTED="+fixtureEntryPassword)
		cmd.Env = append(cmd.Env, refs...)
		out := new(bytes.Buffer)
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, out
	}
	cmd, out := launch([]string{"ONE=bypass://SeedEntry", "TWO=bypass://seed-vault.kdbx/SeedEntry"})
	e.mustShow("secret request pending")
	e.mustShow("Select entry with up/down")
	e.key("Tab")
	e.key("Enter")
	e.mustShow("Approve once")
	e.key("a")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("vault selection failed: %v: %s", err, e.redact(out.String()))
	}
	if out.String() != "approved" {
		t.Fatal("selected batch did not resolve")
	}
	// Direct review closes itself. Wait for the vault to render before
	// starting another request so an Escape can't dismiss the next review.
	e.waitFor("return to vault after approval", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "secret request completed") && !strings.Contains(screen, "REVIEW REQUEST")
	})
	cmd, out = launch([]string{"ONE=bypass://second.kdbx/SeedEntry", "TWO=bypass://seed-vault.kdbx/SeedEntry"})
	e.mustShow("secret request pending")
	e.mustShow("REVIEW REQUEST", "Approve once")
	e.key("a")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("multi-vault batch failed: %v: %s", err, e.redact(out.String()))
	}
	if out.String() != "approved" {
		t.Fatal("multi-vault batch did not resolve")
	}
}

func TestRunChildSurvivesVaultLockAndTUIClose(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRunVault(e)
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("SeedEntry")
	shell, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(e.root, "child-started")
	release := filepath.Join(e.root, "child-release")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, appBinary, "run", "--timeout", "15s", "--", shell, "-c", `touch "$MARKER"; while ! test -f "$RELEASE"; do sleep 0.02; done; test "$RUN_SECRET" = "$EXPECTED" && printf survived`)
	cmd.Dir = e.pickerRoot
	cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "RUN_SECRET=bypass://SeedEntry", "EXPECTED="+fixtureEntryPassword, "MARKER="+marker, "RELEASE="+release)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	e.mustShow("secret request pending")
	e.mustShow("REVIEW REQUEST")
	e.key("a")
	e.waitFor("approved child starts", func() bool { _, err := os.Stat(marker); return err == nil })
	e.key("Escape")
	e.waitFor("return to vault", func() bool { return !strings.Contains(e.capture(), "Deny all") })
	e.key("L")
	e.mustShow("Vault locked")
	e.key("C-c")
	e.waitForCleanQuit()
	if err := os.WriteFile(release, []byte("continue"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child interrupted by vault or TUI: %v: %s", err, e.redact(out.String()))
	}
	if out.String() != "survived" {
		t.Fatal("child lost its environment")
	}
}

func TestRunRejectsCollidingCustomFieldTmux(t *testing.T) {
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
	updated, err := backend.Apply(ctx, db, creds, vault.Change{Kind: vault.EditEntry, EntryUUID: db.Entries[0].UUID, CustomFields: []vault.Field{{Name: "password", Value: "synthetic-custom"}}}, filepath.Join(e.root, "fixture-backups"))
	db.Clear()
	if err != nil {
		t.Fatal(err)
	}
	updated.Clear()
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
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, appBinary, "run", "--timeout", "15s", "--", shell, "-c", `test "$RUN_SECRET" = "$EXPECTED" && printf child-started`)
		cmd.Dir = e.pickerRoot
		cmd.Env = append(os.Environ(), "HOME="+filepath.Join(e.root, "home"), "XDG_CACHE_HOME="+filepath.Join(e.root, "xdg-cache"), "XDG_CONFIG_HOME="+filepath.Join(e.root, "xdg-config"), "RUN_SECRET="+ref, "EXPECTED="+fixtureEntryPassword)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, &out
	}
	collision, collisionOut := launch("bypass://SeedEntry#password")
	if err := collision.Wait(); err == nil {
		t.Fatal("ambiguous reference ran the child")
	}
	if !strings.Contains(collisionOut.String(), "ambiguous") || strings.Contains(collisionOut.String(), "child-started") {
		t.Fatalf("unexpected ambiguous request result: %s", e.redact(collisionOut.String()))
	}
	canonical, canonicalOut := launch("bypass://SeedEntry#Password")
	e.mustShow("REVIEW REQUEST")
	e.key("a")
	if err := canonical.Wait(); err != nil || canonicalOut.String() != "child-started" {
		t.Fatalf("canonical reference failed: %v: %s", err, e.redact(canonicalOut.String()))
	}
}
