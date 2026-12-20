package gokeepasslib

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"math/rand"
	"testing"
)

func TestKDBX31BinarySetContentWritesCompleteGzipStream(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for size := 1; size <= 128; size++ {
		want := make([]byte, size*1024)
		if _, err := rng.Read(want); err != nil {
			t.Fatal(err)
		}
		var binaries Binaries
		binary := binaries.Add(want, WithKDBXv31Binary)
		encoded, err := base64.StdEncoding.DecodeString(string(binary.Content))
		if err != nil {
			t.Fatalf("size %d: decode Base64: %v", len(want), err)
		}
		reader, err := gzip.NewReader(bytes.NewReader(encoded))
		if err != nil {
			t.Fatalf("size %d: open gzip: %v", len(want), err)
		}
		got, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("size %d: gzip round trip failed: read=%v close=%v", len(want), readErr, closeErr)
		}
	}
}
