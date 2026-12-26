//go:build integration

package evals

import (
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestGrandViewGroupingCenteringNotesAndQCloseTmux(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("tmux evals require Unix")
	}
	e := newEval(t)
	defer e.close()
	createRealVault(e)
	e.writeConfig(map[string]any{"grand_view_group_size": 3})
	e.startWith(e.realDB)
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Seed Entry")
	e.key("J")
	e.key("p")
	e.mustShow("Password", "••••••••")
	e.key("G")
	e.mustShow("LARGE VIEW", "positions start at 1")
	e.key("s")
	e.waitFor("configured character background groups", func() bool {
		raw := e.captureEscaped()
		// tmux coalesces adjacent cells with the same attributes. The first
		// three characters share a background; the fourth starts a new group.
		return regexp.MustCompile(`m +2 +-`).MatchString(raw) && !regexp.MustCompile(`- +e`).MatchString(raw)
	})
	centered := false
	for _, line := range strings.Split(e.capture(), "\n") {
		leftByte, rightByte := strings.IndexRune(line, '┌'), strings.IndexRune(line, '┐')
		if leftByte < 0 || rightByte < 0 {
			continue
		}
		left := len([]rune(line[:leftByte]))
		width := len([]rune(line[leftByte:rightByte])) + 1
		right := 120 - left - width
		centered = left > 0 && width < 116 && left-right <= 1 && right-left <= 1
	}
	if !centered {
		e.failWithScreen("Large View did not fit its content and center horizontally", e.capture())
	}
	e.key("q")
	e.waitFor("large view closed", func() bool { return !strings.Contains(e.capture(), "LARGE VIEW") })
	e.mustShow("Seed Entry", "Password", "••••••••")
	e.mustNotShow(fixtureEntryPassword)
	e.key("J")
	e.key("n")
	e.waitFor("jump closed", func() bool { return !strings.Contains(e.capture(), "JUMP TO FIELD") })
	e.key("G")
	e.mustShow("LARGE VIEW", "Notes", "synthetic seed note")
	if strings.Contains(e.capture(), "positions start at 1") {
		e.failWithScreen("Notes used indexed character mode", e.capture())
	}
	e.key("q")
	e.waitFor("large view closed", func() bool { return !strings.Contains(e.capture(), "LARGE VIEW") })
	e.mustShow("Seed Entry")
	e.key("q")
	e.waitForCleanQuit()
}

func TestNavigationActionsAndSessionCleanupTmux(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("tmux evals require Unix")
	}
	e := newEval(t)
	defer e.close()
	createEvalVaults(e, e.db1)
	e.start()
	e.openPath(e.db1)
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Eval Entry")
	palette := func(query string) { e.key("C-p"); e.typeText(query); e.key("Enter") }
	divider := func() int {
		lines := strings.Split(e.capture(), "\n")
		if len(lines) < 5 {
			return -1
		}
		for col, r := range []rune(lines[4]) {
			if r == '│' {
				return col
			}
		}
		return -1
	}
	before := divider()
	if before < 0 {
		t.Fatal("wide view has no sidebar divider")
	}
	drag := func(from, to int) {
		e.typeText(fmt.Sprintf("\x1b[<0;%d;7M", from+1))
		e.typeText(fmt.Sprintf("\x1b[<32;%d;7M", to+1))
		e.typeText(fmt.Sprintf("\x1b[<0;%d;7m", to+1))
	}
	drag(before, before+4)
	e.waitFor("sidebar grew", func() bool { return divider() > before })
	drag(divider(), before)
	e.waitFor("sidebar width restored", func() bool { return divider() == before })
	e.key("J")
	e.key("p")
	e.key("z")
	e.waitFor("zoomed details after jump closes", func() bool {
		screen := e.capture()
		return !strings.Contains(screen, "Jump to Field") && !strings.Contains(screen, "WEBSITE") && strings.Contains(screen, "Details")
	})
	e.mustShow("Details", "Password")
	e.mustNotShow("WEBSITE")
	e.key("z")
	e.mustShow("WEBSITE")
	e.key("/")
	e.typeText("Eval")
	e.key("Enter")
	e.waitFor("accepted search", func() bool {
		return !strings.Contains(e.capture(), "enter apply") && strings.Contains(e.capture(), "/ Eval")
	})
	palette("Settings")
	e.mustShow("SETTINGS")
	e.key("Right")
	e.mustShow("Compact")
	e.key("Up")
	e.key("Enter")
	e.mustSettingsContain(`"appearance": "compact"`)
	t.Run("ASCII toggle", func(t *testing.T) {
		t.Skip("ASCII toggle is hidden in beta")
		palette("Toggle ASCII")
		e.mustSettingsContain(`"ascii": true`)
		e.mustShow("[ 1 Eval Entry ]")
	})
	e.key("?")
	e.mustShow("COMMANDS")
	e.typeText("Large")
	e.mustShow("Large View")
	e.escapeClosed("COMMANDS")
	palette("Change PIN")
	e.mustShow("SET SESSION PIN")
	e.typeText("2468")
	e.key("Enter")
	e.mustShow("CONFIRM SESSION PIN")
	e.typeText("2468")
	e.key("Enter")
	e.mustShow("session pin set")
	e.key("t")
	e.mustShow("2 Eval Entry")
	palette("Close Vault")
	e.mustShow("bypass", "VAULTS", "Open", "first.kdbx")
	e.key("Enter")
	e.mustShow("UNLOCK VAULT")
	e.typeText(fixturePassword)
	e.key("Enter")
	e.mustShow("Eval Entry")
	e.key("q")
	e.waitForCleanQuit()
}
