package gokeepasslib

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestKDBX3RejectsModifiedHeaderAndBlocks(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials("test fixture")
	var output bytes.Buffer
	if err := NewEncoder(&output).Encode(db); err != nil {
		t.Fatal(err)
	}
	original := output.Bytes()
	headerLen := len(db.Header.RawData)
	decode := func(data []byte) error {
		decoded := mustNewDatabase()
		decoded.Credentials = NewPasswordCredentials("test fixture")
		return NewDecoder(bytes.NewReader(data)).Decode(decoded)
	}
	if err := decode(original); err != nil {
		t.Fatalf("valid file: %v", err)
	}
	t.Run("header", func(t *testing.T) {
		damaged := bytes.Clone(original)
		for pos := 12; pos+3 <= headerLen; {
			id := damaged[pos]
			length := int(binary.LittleEndian.Uint16(damaged[pos+1 : pos+3]))
			pos += 3
			if id == headerIDProtectedStreamKey {
				damaged[pos] ^= 1
				break
			}
			pos += length
		}
		if err := decode(damaged); !errors.Is(err, errHeaderSHA256MisMatching) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("block hash", func(t *testing.T) {
		key, err := db.getTransformedKey()
		if err != nil {
			t.Fatal(err)
		}
		cipher, err := db.GetEncrypterManager(key)
		if err != nil {
			t.Fatal(err)
		}
		plaintext := cipher.Decrypt(original[headerLen:])
		plaintext[len(db.Header.FileHeaders.StreamStartBytes)+4] ^= 1
		damaged := append(bytes.Clone(original[:headerLen]), cipher.Encrypt(plaintext)...)
		if err := decode(damaged); err == nil {
			t.Fatal("accepted modified block hash")
		}
	})
	t.Run("truncated ciphertext", func(t *testing.T) {
		for _, n := range []int{headerLen, len(original) - 1, len(original) - 16} {
			if err := decode(original[:n]); err == nil {
				t.Fatalf("accepted file truncated at %d", n)
			}
		}
	})
}

func TestKDBX3BlockIntegrity(t *testing.T) {
	var blocks bytes.Buffer
	composeContentBlocks31(&blocks, []byte("block content"))
	original := blocks.Bytes()
	tests := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"index", func(b []byte) []byte { b[0]++; return b }},
		{"hash", func(b []byte) []byte { b[4]++; return b }},
		{"data", func(b []byte) []byte { b[40]++; return b }},
		{"length", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[36:40], ^uint32(0)); return b }},
		{"terminator index", func(b []byte) []byte { b[len(b)-40]++; return b }},
		{"terminator hash", func(b []byte) []byte { b[len(b)-36]++; return b }},
		{"missing terminator", func(b []byte) []byte { return b[:len(b)-40] }},
		{"short header", func(b []byte) []byte { return b[:39] }},
		{"short data", func(b []byte) []byte { return b[:41] }},
	}
	if _, err := decomposeContentBlocks31(bytes.NewReader(original)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decomposeContentBlocks31(bytes.NewReader(tc.mutate(bytes.Clone(original)))); err == nil {
				t.Fatal("accepted malformed block")
			}
		})
	}
}

func TestDecodePropagatesInputReadError(t *testing.T) {
	expected := errors.New("input failed")
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials("test fixture")
	var header bytes.Buffer
	if err := db.Header.writeTo(&header); err != nil {
		t.Fatal(err)
	}
	err := NewDecoder(io.MultiReader(&header, failingReader{expected})).Decode(db)
	if !errors.Is(err, expected) {
		t.Fatalf("got %v", err)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestKDBX3OptionalHeaderHash(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials("test fixture")
	var encoded bytes.Buffer
	if err := NewEncoder(&encoded).Encode(db); err != nil {
		t.Fatal(err)
	}
	decoded := mustNewDatabase()
	decoded.Credentials = NewPasswordCredentials("test fixture")
	if err := NewDecoder(bytes.NewReader(encoded.Bytes())).Decode(decoded); err != nil {
		t.Fatal(err)
	}
	key, err := decoded.getTransformedKey()
	if err != nil {
		t.Fatal(err)
	}
	hash := []byte(decoded.Content.Meta.HeaderHash)
	for _, tc := range []struct {
		name        string
		replacement []byte
		accepted    bool
	}{
		{"missing", nil, true},
		{"invalid base64", []byte("!"), false},
		{"wrong length", []byte("AA=="), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := bytes.Replace(decoded.Content.RawData, hash, tc.replacement, 1)
			content, err := encodeRawContent(decoded, raw, key)
			if err != nil {
				t.Fatal(err)
			}
			file := append(bytes.Clone(decoded.Header.RawData), content...)
			target := mustNewDatabase()
			target.Credentials = NewPasswordCredentials("test fixture")
			err = NewDecoder(bytes.NewReader(file)).Decode(target)
			if (err == nil) != tc.accepted {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
