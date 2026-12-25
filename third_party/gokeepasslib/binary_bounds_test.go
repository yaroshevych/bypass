package gokeepasslib

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"testing"
)

func TestCompressedBinaryDecodeIsBounded(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	chunk := make([]byte, 1<<20)
	for written := 0; written <= maxDecodedBinaryBytes; written += len(chunk) {
		if _, err := writer.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	binary := Binary{Content: []byte(base64.StdEncoding.EncodeToString(compressed.Bytes()))}
	binary.Compressed.Bool = true
	if data, err := binary.GetContentBytes(); !errors.Is(err, ErrCorruptedDatabase) || data != nil {
		t.Fatalf("oversized compressed binary = %d bytes, error %v; want malformed error", len(data), err)
	}
}
