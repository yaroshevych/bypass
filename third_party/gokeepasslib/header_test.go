package gokeepasslib

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func TestRejectsInvalidSignatureAndVersion(t *testing.T) {
	tests := []struct {
		name   string
		kdbx3  bool
		mutate func(*DBHeader)
	}{
		{"base signature", false, func(header *DBHeader) {
			header.Signature.BaseSignature[0] ^= 0xff
		}},
		{"secondary signature", false, func(header *DBHeader) {
			header.Signature.SecondarySignature[0] ^= 0xff
		}},
		{"unknown major version", false, func(header *DBHeader) {
			header.Signature.MajorVersion = 9
			header.Signature.MinorVersion = 9
		}},
		{"unknown KDBX 5 version", false, func(header *DBHeader) {
			header.Signature.MajorVersion = 5
			header.Signature.MinorVersion = 0
		}},
		{"unsupported KDBX3 minor version", true, func(header *DBHeader) {
			header.Signature.MajorVersion = 3
			header.Signature.MinorVersion = 0
		}},
		{"unsupported KDBX4 minor version", false, func(header *DBHeader) {
			header.Signature.MajorVersion = 4
			header.Signature.MinorVersion = 2
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := mustNewDatabase(WithDatabaseKDBXVersion4())
			if tc.kdbx3 {
				db = mustNewDatabase(WithDatabaseKDBXVersion3())
			}
			db.Credentials = NewPasswordCredentials("fixture")
			tc.mutate(db.Header)
			var encoded bytes.Buffer
			if err := NewEncoder(&encoded).Encode(db); err != nil {
				t.Fatal(err)
			}
			decoded := mustNewDatabase()
			decoded.Credentials = NewPasswordCredentials("fixture")
			err := NewDecoder(bytes.NewReader(encoded.Bytes())).Decode(decoded)
			if !errors.Is(err, ErrCorruptedDatabase) {
				t.Fatalf("decode error = %v, want corrupted database", err)
			}
			if tc.name == "base signature" || tc.name == "secondary signature" {
				var invalid ErrInvalidSignature
				if !errors.As(err, &invalid) {
					t.Fatalf("decode error = %v, want invalid signature error", err)
				}
			}
		})
	}
}

func TestReadFileHeaderCorrupted(t *testing.T) {
	cases := []struct {
		title string
		id    uint8
		data  []byte
	}{
		{
			title: "compression flags too short",
			id:    headerIDCompressionsFlags,
			data:  []byte{0x01},
		},
		{
			title: "transform rounds too short",
			id:    headerIDTransformRounds,
			data:  []byte{0x01, 0x02, 0x03, 0x04},
		},
		{
			title: "inner random stream ID missing",
			id:    headerIDInnerRandomStream,
			data:  []byte{},
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			err := new(FileHeaders).readFileHeader(c.id, c.data)
			if !errors.Is(err, ErrCorruptedDatabase) {
				t.Fatalf("Received error '%v', expected '%v'", err, ErrCorruptedDatabase)
			}
		})
	}
}

func TestReadKdfParametersCorrupted(t *testing.T) {
	cases := []struct {
		title string
		name  string
		value []byte
	}{
		{
			title: "rounds too short",
			name:  "R",
			value: []byte{0x01},
		},
		{
			title: "salt too short",
			name:  "S",
			value: bytes.Repeat([]byte{0x01}, 16),
		},
		{
			title: "parallelism missing",
			name:  "P",
			value: []byte{},
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			var data bytes.Buffer
			binary.Write(&data, binary.LittleEndian, uint16(0x0100))
			data.WriteByte(0x42)
			binary.Write(&data, binary.LittleEndian, int32(len(c.name)))
			data.WriteString(c.name)
			binary.Write(&data, binary.LittleEndian, int32(len(c.value)))
			data.Write(c.value)
			data.WriteByte(0x00)

			err := new(KdfParameters).readKdfParameters(data.Bytes())
			if !errors.Is(err, ErrCorruptedDatabase) {
				t.Fatalf("Received error '%v', expected '%v'", err, ErrCorruptedDatabase)
			}
		})
	}
}

func TestReadVariantDictionaryNegativeLength(t *testing.T) {
	var data bytes.Buffer
	binary.Write(&data, binary.LittleEndian, uint16(0x0100))
	data.WriteByte(0x42)
	binary.Write(&data, binary.LittleEndian, int32(-1))

	err := new(VariantDictionary).readVariantDictionary(data.Bytes())
	if !errors.Is(err, ErrCorruptedDatabase) {
		t.Fatalf("Received error '%v', expected '%v'", err, ErrCorruptedDatabase)
	}
}
