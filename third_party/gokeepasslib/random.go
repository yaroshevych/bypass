package gokeepasslib

import (
	"crypto/rand"
	"fmt"
	"io"
)

// randRead is the package's random source. Tests replace it to inject failures.
var randRead = rand.Read

func fillRandom(buf []byte) error {
	n, err := randRead(buf)
	if err != nil {
		return fmt.Errorf("gokeepasslib: random read failed: %w", err)
	}
	if n != len(buf) {
		return fmt.Errorf("gokeepasslib: random read incomplete: %w", io.ErrUnexpectedEOF)
	}
	return nil
}
