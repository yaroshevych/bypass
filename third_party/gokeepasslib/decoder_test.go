package gokeepasslib

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"
)

func TestDecodeRawContentTruncatedGzip(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials(examplePassword)

	transformedKey, err := db.getTransformedKey()
	if err != nil {
		t.Fatalf("Failed to transform key: %s", err)
	}

	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	w.Write(xmlHeader)
	w.Close()

	// Encode the truncated gzip stream as is and decode it as compressed content
	db.Header.FileHeaders.CompressionFlags = NoCompressionFlag
	encoded, err := encodeRawContent(db, compressed.Bytes()[:compressed.Len()-4], transformedKey)
	if err != nil {
		t.Fatalf("Failed to encode content: %s", err)
	}
	db.Header.FileHeaders.CompressionFlags = GzipCompressionFlag

	err = decodeRawContent(db, encoded, transformedKey)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Received error '%v', expected '%v'", err, io.ErrUnexpectedEOF)
	}
}

func TestReadBytes(t *testing.T) {
	cases := []struct {
		title        string
		data         []byte
		length       int64
		expectedData []byte
		expectedErr  error
	}{
		{
			title:        "exact length",
			data:         []byte{0x01, 0x02, 0x03},
			length:       3,
			expectedData: []byte{0x01, 0x02, 0x03},
		},
		{
			title:        "shorter length",
			data:         []byte{0x01, 0x02, 0x03},
			length:       2,
			expectedData: []byte{0x01, 0x02},
		},
		{
			title:        "zero length",
			data:         []byte{0x01},
			length:       0,
			expectedData: []byte{},
		},
		{
			title:       "length beyond the data",
			data:        []byte{0x01, 0x02, 0x03},
			length:      0xffffffff,
			expectedErr: io.ErrUnexpectedEOF,
		},
		{
			title:       "negative length",
			data:        []byte{0x01, 0x02, 0x03},
			length:      -1,
			expectedErr: ErrCorruptedDatabase,
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			data, err := readBytes(bytes.NewReader(c.data), c.length)
			if !errors.Is(err, c.expectedErr) {
				t.Fatalf("Received error '%v', expected '%v'", err, c.expectedErr)
			}
			if !bytes.Equal(data, c.expectedData) {
				t.Fatalf("Received data '% x', expected '% x'", data, c.expectedData)
			}
		})
	}
}

func TestDecodeRawContentInvalidEncryptionIV(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials(examplePassword)

	transformedKey, err := db.getTransformedKey()
	if err != nil {
		t.Fatalf("Failed to transform key: %s", err)
	}

	encoded, err := encodeRawContent(db, xmlHeader, transformedKey)
	if err != nil {
		t.Fatalf("Failed to encode content: %s", err)
	}
	db.Header.FileHeaders.EncryptionIV = db.Header.FileHeaders.EncryptionIV[:8]

	err = decodeRawContent(db, encoded, transformedKey)
	if !errors.Is(err, ErrCorruptedDatabase) {
		t.Fatalf("Received error '%v', expected '%v'", err, ErrCorruptedDatabase)
	}
}
