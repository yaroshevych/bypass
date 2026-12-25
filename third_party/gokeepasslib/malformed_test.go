package gokeepasslib

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestMalformedHeaderValues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    uint8
		value []byte
	}{
		{"compression", headerIDCompressionsFlags, []byte{1}},
		{"rounds", headerIDTransformRounds, []byte{1}},
		{"stream ID", headerIDInnerRandomStream, []byte{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var headers FileHeaders
			if err := headers.readFileHeader(tc.id, tc.value); err == nil {
				t.Fatal("accepted invalid header value")
			}
		})
	}
	var header bytes.Buffer
	header.WriteByte(headerIDComment)
	_ = binary.Write(&header, binary.LittleEndian, uint32(maxHeaderFieldBytes+1))
	if err := new(FileHeaders).readHeader4(&header); err == nil {
		t.Fatal("accepted oversized header field")
	}
}

func TestMalformedVariantDictionary(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		nameLength, valueLength int32
	}{
		{"negative name", -1, 0}, {"huge name", 1 << 30, 0},
		{"negative value", 1, -1}, {"huge value", 1, 1 << 30},
		{"truncated value", 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input bytes.Buffer
			_ = binary.Write(&input, binary.LittleEndian, uint16(256))
			input.WriteByte(0x42)
			_ = binary.Write(&input, binary.LittleEndian, tc.nameLength)
			if tc.nameLength == 1 {
				input.WriteByte('x')
				_ = binary.Write(&input, binary.LittleEndian, tc.valueLength)
			}
			if err := new(VariantDictionary).readVariantDictionary(input.Bytes()); err == nil {
				t.Fatal("accepted invalid dictionary")
			}
		})
	}
	for _, name := range []string{"$UUID", "S", "R", "I", "M", "P", "V"} {
		t.Run("short "+name, func(t *testing.T) {
			dict := &VariantDictionary{Version: 256, Items: []*VariantDictionaryItem{{Type: variantDictionaryTypeBinary, Name: []byte(name), NameLength: int32(len(name)), Value: []byte{1}, ValueLength: 1}}}
			var header bytes.Buffer
			if err := writeTo4VariantDictionary(&header, headerIDKdfParameters, dict); err != nil {
				t.Fatal(err)
			}
			var fields FileHeaders
			if err := fields.readHeader4(&header); err == nil {
				t.Fatal("accepted short KDF value")
			}
		})
	}
}

func TestMalformedBlocksAndInnerHeader(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"KDBX3 truncated header", func() error { _, err := decomposeContentBlocks31(bytes.NewReader(make([]byte, 39))); return err }},
		{"KDBX3 oversized block", func() error {
			b := make([]byte, 40)
			binary.LittleEndian.PutUint32(b[36:], maxContentBlockBytes+1)
			_, err := decomposeContentBlocks31(bytes.NewReader(b))
			return err
		}},
		{"KDBX4 truncated header", func() error {
			_, err := decomposeContentBlocks4(bytes.NewReader(make([]byte, 35)), nil, nil)
			return err
		}},
		{"KDBX4 truncated data", func() error {
			b := make([]byte, 36)
			binary.LittleEndian.PutUint32(b[32:], 1)
			_, err := decomposeContentBlocks4(bytes.NewReader(b), nil, nil)
			return err
		}},
		{"KDBX4 oversized block", func() error {
			b := make([]byte, 36)
			binary.LittleEndian.PutUint32(b[32:], maxContentBlockBytes+1)
			_, err := decomposeContentBlocks4(bytes.NewReader(b), nil, nil)
			return err
		}},
		{"inner negative size", func() error { b := []byte{1, 255, 255, 255, 255}; return new(InnerHeader).readFrom(bytes.NewReader(b)) }},
		{"inner huge size", func() error { b := []byte{1, 255, 255, 255, 127}; return new(InnerHeader).readFrom(bytes.NewReader(b)) }},
		{"inner short ID", func() error { b := []byte{1, 1, 0, 0, 0, 0}; return new(InnerHeader).readFrom(bytes.NewReader(b)) }},
		{"inner empty binary", func() error { b := []byte{3, 0, 0, 0, 0}; return new(InnerHeader).readFrom(bytes.NewReader(b)) }},

		{"short KDBX3 ciphertext", func() error {
			db := mustNewDatabase(WithDatabaseKDBXVersion3())
			db.Credentials = NewPasswordCredentials("fixture")
			key, err := db.getTransformedKey()
			if err != nil {
				return err
			}
			return decodeRawContent(db, []byte{1}, key)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); err == nil {
				t.Fatal("accepted malformed input")
			}
		})
	}
}

func TestKDFResourceLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Database)
	}{
		{"missing KDF", func(db *Database) { db.Header.FileHeaders.KdfParameters = nil }},
		{"memory", func(db *Database) { db.Header.FileHeaders.KdfParameters.Memory = maxKDFMemoryBytes + 1 }},
		{"argon2id memory", func(db *Database) {
			p := db.Header.FileHeaders.KdfParameters
			p.UUID = KdfArgon2id
			p.Memory = maxKDFMemoryBytes + 1
		}},
		{"iterations", func(db *Database) { db.Header.FileHeaders.KdfParameters.Iterations = maxKDFIterations + 1 }},
		{"zero iterations", func(db *Database) { db.Header.FileHeaders.KdfParameters.Iterations = 0 }},
		{"parallelism", func(db *Database) { db.Header.FileHeaders.KdfParameters.Parallelism = maxKDFParallelism + 1 }},
		{"zero parallelism", func(db *Database) { db.Header.FileHeaders.KdfParameters.Parallelism = 0 }},
		{"combined work", func(db *Database) {
			p := db.Header.FileHeaders.KdfParameters
			p.Memory = maxKDFMemoryBytes
			p.Iterations = maxKDFIterations
		}},
		{"AES rounds", func(db *Database) {
			p := db.Header.FileHeaders.KdfParameters
			p.UUID = KdfAES4
			p.Rounds = maxAESRounds + 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := mustNewDatabase(WithDatabaseKDBXVersion4())
			db.Credentials = NewPasswordCredentials("fixture")
			tc.change(db)
			if _, err := db.getTransformedKey(); err == nil {
				t.Fatal("accepted excessive KDF")
			}
		})
	}
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials("fixture")
	db.Header.FileHeaders.TransformRounds = maxAESRounds + 1
	if _, err := db.getTransformedKey(); err == nil {
		t.Fatal("accepted excessive KDBX3 KDF rounds")
	}
}

func TestKDBX4RejectsTruncatedGzip(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion4())
	db.Credentials = NewPasswordCredentials("fixture")
	key, err := db.getTransformedKey()
	if err != nil {
		t.Fatal(err)
	}
	var zipped bytes.Buffer
	writer := gzip.NewWriter(&zipped)
	if _, err := writer.Write([]byte("complete content")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	truncated := zipped.Bytes()[:zipped.Len()-4]
	cipher, err := db.GetEncrypterManager(key)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := cipher.Encrypt(truncated)
	var blocks bytes.Buffer
	composeContentBlocks4(&blocks, encrypted, db.Header.FileHeaders.MasterSeed, key)
	if err := decodeRawContent(db, blocks.Bytes(), key); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v", err)
	}
}

func TestBoundedRead(t *testing.T) {
	if _, err := readBounded(bytes.NewReader([]byte("12345")), 4, "test"); err == nil {
		t.Fatal("accepted oversized content")
	}
	if data, err := readBounded(bytes.NewReader([]byte("1234")), 4, "test"); err != nil || string(data) != "1234" {
		t.Fatalf("boundary: %q, %v", data, err)
	}
}
