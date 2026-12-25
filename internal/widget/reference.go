package widget

import (
	"errors"
	"path/filepath"
	"strings"

	"bypass/internal/run"
)

// FieldReference produces an absolute Bypass URI for a vault entry field.
// groupPath contains the group components relative to the vault's root.
func FieldReference(vaultPath, groupPath, title, field string) (string, error) {
	if !filepath.IsAbs(vaultPath) || filepath.Clean(vaultPath) != vaultPath {
		return "", errors.New("invalid vault path")
	}
	if !run.ValidReferenceComponent(title) || !run.ValidReferenceComponent(field) {
		return "", errors.New("entry or field name cannot be used in a reference")
	}
	groupPath = strings.Trim(groupPath, "/")
	parts := []string{strings.TrimPrefix(vaultPath, "/")}
	if groupPath != "" {
		parts = append(parts, groupPath)
	}
	parts = append(parts, title)
	ref := "bypass:///" + strings.Join(parts, "/") + "#" + field
	if _, err := run.ParseReference(ref); err != nil {
		return "", err
	}
	return ref, nil
}

func relativeFieldReference(groupPath, title, field string) (string, error) {
	if !run.ValidReferenceComponent(title) || !run.ValidReferenceComponent(field) {
		return "", errors.New("entry or field name cannot be used in a reference")
	}
	parts := []string{}
	if groupPath != "" {
		parts = append(parts, groupPath)
	}
	parts = append(parts, title)
	ref := "bypass://" + strings.Join(parts, "/") + "#" + field
	if _, err := run.ParseReference(ref); err != nil {
		return "", err
	}
	return ref, nil
}
