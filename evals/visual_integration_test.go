//go:build integration

package evals

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var lockedPath = regexp.MustCompile(`(?m)^  /[^\n]+`)
var modifiedDate = regexp.MustCompile(`Modified \d{4}-\d{2}-\d{2}`)

func TestTerminalScreens(t *testing.T) {
	for _, layout := range []string{"classic", "compact"} {
		for _, size := range []string{"wide", "narrow"} {
			t.Run(layout+"/"+size, func(t *testing.T) {
				t.Parallel()
				e := newEval(t)
				defer e.close()
				createRealVault(e)
				e.writeConfig(map[string]any{"appearance": layout, "theme": "nord"})
				width := 120
				if size == "narrow" {
					width = 82
				}
				e.startSized(appBinary, width, 35, "vaults/seed-vault.kdbx")
				e.mustShow("UNLOCK VAULT", "seed-vault.kdbx")
				snapshot := func(name string) {
					t.Helper()
					file := filepath.Join("testdata", "screens", layout+"-"+size+"-"+name+".golden")
					capture := func() string {
						screen := e.capture()
						if strings.Contains(screen, fixtureEntryPassword) || strings.Contains(screen, fixturePassword) {
							t.Fatal("unmasked credential in screen")
						}
						if name == "locked" {
							screen = lockedPath.ReplaceAllString(screen, "  <fixture>/seed-vault.kdbx")
						}
						screen = modifiedDate.ReplaceAllString(screen, "Modified YYYY-MM-DD")
						return strings.TrimRight(e.redact(screen), "\n") + "\n"
					}
					if os.Getenv("BYPASS_UPDATE_SCREENS") == "1" {
						if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(file, []byte(capture()), 0600); err != nil {
							t.Fatal(err)
						}
						return
					}
					want, err := os.ReadFile(file)
					if err != nil {
						t.Fatal(err)
					}
					e.waitFor(file, func() bool { return capture() == string(want) })
				}
				snapshot("unlock")
				e.typeText(fixturePassword)
				e.key("Enter")
				e.mustShow("Seed Entry")
				e.key("J")
				e.key("p")
				e.mustShow("seed-user", "c copy · v reveal")
				snapshot("details")
				e.key("e")
				e.mustShow("Generate Password")
				snapshot("editor")
				e.typeText(" draft")
				e.key("Escape")
				e.mustShow("Discard")
				snapshot("confirm")
				e.key("Left")
				e.key("Enter")
				e.waitFor("discarded", func() bool {
					return !strings.Contains(e.capture(), "Generate Password") && strings.Contains(e.capture(), "Seed Entry")
				})
				e.key("L")
				e.mustShow("Vault locked", "enter to unlock")
				snapshot("locked")
				e.key("q")
				e.waitForCleanQuit()
			})
		}
	}
}
