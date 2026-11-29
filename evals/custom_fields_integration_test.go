//go:build integration

package evals

import (
	"strings"
	"testing"
)

func TestConcealedCustomFieldTmux(t *testing.T) {
	for _, layout := range []string{"classic", "compact"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			e := newEval(t)
			defer e.close()
			createRealVault(e)
			const value = "synthetic-field-731"
			e.secrets = append(e.secrets, value)
			e.writeConfig(map[string]any{"appearance": layout})
			e.startWith(e.realDB)
			unlock := func() {
				e.mustShow("UNLOCK VAULT")
				e.typeText(fixturePassword)
				e.key("Enter")
				e.mustShow("Seed Entry")
			}
			unlock()
			e.key("Right")
			e.key("e")
			e.mustShow("Custom Fields (0)")
			clickVisibleText(t, e, "Custom Fields (0)")
			e.mustShow("No custom fields")
			e.key("a")
			e.mustShow("Field name", "Field value")
			e.typeText("RecoveryToken")
			e.key("Tab")
			e.typeText(value)
			e.mustShow(value)
			clickVisibleText(t, e, "Concealed")
			e.mustShow("[x] Concealed")
			e.mustNotShow(value)
			e.key("C-r")
			e.mustShow(value)
			e.key("C-r")
			e.waitFor("field masked again", func() bool { return !strings.Contains(e.capture(), value) })
			e.key("C-s")
			e.waitFor("field list", func() bool {
				s := e.capture()
				return strings.Contains(s, "RecoveryToken") && !strings.Contains(s, "Concealed")
			})
			e.key("Down")
			e.key("Down")
			e.key("Enter")
			e.mustShow("Custom Fields (1)")
			e.key("C-s")
			e.mustShow("saved · backup created")
			e.key("L")
			e.mustShow("Vault locked")
			e.key("Enter")
			unlock()
			e.key("Right")
			e.key("e")
			e.mustShow("Custom Fields (1)")
			clickVisibleText(t, e, "Custom Fields (1)")
			e.mustShow("RecoveryToken")
			e.key("Enter")
			e.mustShow("[x] Concealed", "ctrl+r reveal")
			e.mustNotShow(value)
			e.key("C-r")
			e.mustShow(value)
			e.key("Escape")
			e.mustShow("Add New")
			e.mustNotShow(value)
			e.key("Escape")
			e.mustShow("Generate Password")
			e.key("Escape")
			e.mustShow("Seed Entry")
			e.key("q")
			e.waitForCleanQuit()
		})
	}
}
