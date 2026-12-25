// Package run contains the building blocks for approved secret injection.
package run

import (
	wipebuf "bypass/internal/secret"
	"bytes"
	"fmt"
	"strings"
)

// Reference is a parsed secret reference with its original URI.
type Reference struct {
	Raw        string
	Absolute   bool
	Components []string
	Field      string
}

// SubstituteBytes is the owned-buffer counterpart to Substitute. The caller
// owns the returned buffer and must clear it when it contains resolved values.
func SubstituteBytes(value []byte, resolve func(Reference) ([]byte, error)) ([]byte, error) {
	if bytes.HasPrefix(value, []byte("bypass://")) {
		ref, err := ParseReference(string(value))
		if err != nil {
			return nil, err
		}
		resolved, err := resolve(ref)
		if err != nil {
			return nil, err
		}
		return append([]byte(nil), resolved...), nil
	}
	var out []byte
	for {
		i := bytes.Index(value, []byte("${bypass://"))
		if i < 0 {
			out = appendOwned(out, value...)
			return out, nil
		}
		out = appendOwned(out, value[:i]...)
		value = value[i+2:]
		end := bytes.IndexByte(value, '}')
		if end < 0 {
			wipebuf.Wipe(out)
			return nil, fmt.Errorf("unterminated secret reference")
		}
		ref, err := ParseReference(string(value[:end]))
		if err != nil {
			wipebuf.Wipe(out)
			return nil, err
		}
		secret, err := resolve(ref)
		if err != nil {
			wipebuf.Wipe(out)
			return nil, err
		}
		out = appendOwned(out, secret...)
		value = value[end+1:]
	}
}

func appendOwned(dst []byte, src ...byte) []byte {
	if len(dst)+len(src) <= cap(dst) {
		return append(dst, src...)
	}
	out := make([]byte, len(dst)+len(src))
	copy(out, dst)
	copy(out[len(dst):], src)
	wipebuf.Wipe(dst)
	return out
}

// ParseReference parses a standalone bypass URI. Vault identification and
// ambiguity are resolved against open vaults, not by the parser.
func ParseReference(s string) (Reference, error) {
	var r Reference
	if !strings.HasPrefix(s, "bypass://") {
		return r, fmt.Errorf("invalid secret reference")
	}
	rest := strings.TrimPrefix(s, "bypass://")
	path, field, hasField := strings.Cut(rest, "#")
	if strings.Contains(field, "#") || path == "" {
		return r, fmt.Errorf("invalid secret reference")
	}
	r.Absolute = strings.HasPrefix(path, "/")
	if r.Absolute {
		path = strings.TrimPrefix(path, "/")
	}
	if path == "" {
		return r, fmt.Errorf("empty secret path")
	}
	for _, part := range strings.Split(path, "/") {
		if !ValidReferenceComponent(part) {
			return Reference{}, fmt.Errorf("invalid secret reference: components must contain only ASCII letters, digits, _, - or .")
		}
		r.Components = append(r.Components, part)
	}
	r.Field = "password"
	if hasField {
		if !ValidReferenceComponent(field) {
			return Reference{}, fmt.Errorf("invalid secret reference: field must contain only ASCII letters, digits, _, - or .")
		}
		r.Field = field
	}
	r.Raw = s
	return r, nil
}

// ValidReferenceComponent reports whether a URI component has the supported spelling.
func ValidReferenceComponent(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// Substitute replaces standalone or explicitly braced references. It never
// includes reference values in errors.
func Substitute(value string, resolve func(Reference) (string, error)) (string, error) {
	if strings.HasPrefix(value, "bypass://") {
		ref, err := ParseReference(value)
		if err != nil {
			return "", err
		}
		return resolve(ref)
	}
	var out strings.Builder
	for {
		i := strings.Index(value, "${bypass://")
		if i < 0 {
			out.WriteString(value)
			return out.String(), nil
		}
		out.WriteString(value[:i])
		value = value[i+2:]
		end := strings.IndexByte(value, '}')
		if end < 0 {
			return "", fmt.Errorf("unterminated secret reference")
		}
		ref, err := ParseReference(value[:end])
		if err != nil {
			return "", err
		}
		secret, err := resolve(ref)
		if err != nil {
			return "", err
		}
		out.WriteString(secret)
		value = value[end+1:]
	}
}
