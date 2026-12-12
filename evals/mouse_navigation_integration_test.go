//go:build integration

package evals

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"bypass/internal/vault"
	"bypass/internal/vaulttest"
)

func TestInteractiveMouseNavigationAndResizedDeleteDialog(t *testing.T) {
	t.Parallel()
	e := newEval(t)
	defer e.close()
	createRealVault(e)
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry")

	// Click the sidebar, entry row, and a detail field. The footer confirms that
	// the detail pane has focus after the field click.
	clickVisibleTextOccurrence(t, e, "Passwords", 1)
	e.mustShow("Seed Entry")
	clickVisibleText(t, e, "Seed Entry")
	clickVisibleText(t, e, "synthetic seed note")
	e.mustShow("c copy · v reveal · e edit")

	// Open a palette result with the mouse, then return to the selected entry.
	e.key("C-p")
	e.typeText("Settings")
	e.mustShow("Settings…")
	clickVisibleText(t, e, "Settings…")
	e.mustShow("SETTINGS", "Macchiato")
	e.key("Escape")
	e.waitFor("settings palette closed", func() bool { return !strings.Contains(e.capture(), "SETTINGS") })
	e.mustShow("Seed Entry")

	// Cancel and confirm the entry dialog at two terminal sizes by clicking its
	// action buttons. The confirmed move is checked after reopening the vault.
	clickVisibleText(t, e, "Seed Entry")
	e.key("DC")
	e.mustShow("DELETE", "Cancel")
	resizeDialog := func(width, height int) {
		e.resize(width, height)
		e.waitFor("resized delete actions", func() bool {
			screen := e.capture()
			if strings.Count(screen, "\n") != height {
				return false
			}
			for _, line := range strings.Split(screen, "\n") {
				if strings.Contains(line, "Cancel") && ((width == 72 && strings.HasPrefix(line, "█Cancel")) || (width == 100 && strings.Contains(line, "│"))) && strings.Contains(line, "esc") {
					return true
				}
			}
			return false
		})
	}
	resizeDialog(72, 22)
	clickVisibleText(t, e, "Cancel")
	e.waitFor("delete dialog canceled", func() bool { return !strings.Contains(e.capture(), "DELETE") })
	e.mustShow("Seed Entry")
	e.key("DC")
	e.mustShow("DELETE", "Cancel")
	resizeDialog(100, 30)
	clickVisibleText(t, e, "Delete")
	e.waitFor("entry moved to recycle bin", func() bool {
		screen := e.capture()
		return strings.Contains(screen, "saved · backup created") && !strings.Contains(screen, "DELETE") && !strings.Contains(screen, "Working…")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	creds := vault.Credentials{Password: []byte(fixturePassword)}
	defer creds.Clear()
	db, err := vaulttest.NewBackend().Open(ctx, e.realDB, creds)
	if err != nil {
		t.Fatal("independent reopen after mouse delete:", err)
	}
	defer db.Clear()
	if len(db.Entries) != 1 || db.Entries[0].Get("Title") != "Seed Entry" || !db.Entries[0].Recycled {
		t.Fatal("mouse delete did not persist in recycle bin")
	}
	e.key("q")
	e.waitForCleanQuit()
}

func clickVisibleTextOccurrence(t *testing.T, e *evalSession, label string, occurrence int) {
	t.Helper()
	rows := strings.Split(e.capture(), "\n")
	seen := 0
	for y, row := range rows {
		for offset := 0; offset <= len(row); {
			x := strings.Index(row[offset:], label)
			if x < 0 {
				break
			}
			x += offset
			if seen == occurrence {
				column := len([]rune(row[:x])) + 1
				mouse := fmt.Sprintf("\x1b[<0;%d;%d", column, y+1)
				e.typeText(mouse + "M" + mouse + "m")
				return
			}
			seen++
			offset = x + len(label)
		}
	}
	t.Fatalf("visible text %q occurrence %d missing from screen", label, occurrence)
}
