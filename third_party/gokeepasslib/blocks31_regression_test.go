package gokeepasslib

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestComposeContentBlocks31Sequential(t *testing.T) {
	for _, size := range []int{0, 1, blockSplitRate, blockSplitRate + 1, 2*blockSplitRate + 31} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i*31 + i/251)
		}
		var encoded bytes.Buffer
		composeContentBlocks31(&encoded, data)
		reader := bytes.NewReader(encoded.Bytes())
		offset := 0
		for index := uint32(0); ; index++ {
			var gotIndex, length uint32
			var hash [32]byte
			if err := binary.Read(reader, binary.LittleEndian, &gotIndex); err != nil {
				t.Fatal(err)
			}
			if err := binary.Read(reader, binary.LittleEndian, &hash); err != nil {
				t.Fatal(err)
			}
			if err := binary.Read(reader, binary.LittleEndian, &length); err != nil {
				t.Fatal(err)
			}
			if gotIndex != index {
				t.Fatalf("size %d: index %d, want %d", size, gotIndex, index)
			}
			if length == 0 {
				if hash != ([32]byte{}) || offset != size || reader.Len() != 0 {
					t.Fatalf("size %d: invalid terminator or trailing data", size)
				}
				break
			}
			if length > blockSplitRate || int(length) > size-offset {
				t.Fatalf("size %d: invalid block length %d", size, length)
			}
			block := make([]byte, length)
			if _, err := io.ReadFull(reader, block); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(block, data[offset:offset+int(length)]) || sha256.Sum256(block) != hash {
				t.Fatalf("size %d: invalid block at %d", size, offset)
			}
			offset += int(length)
		}
	}
}

func TestDecodeKDBX3RejectsDamagedGzip(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte("complete content")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		damage func([]byte) []byte
		want   error
	}{
		{"truncated", func(b []byte) []byte { return b[:len(b)-4] }, io.ErrUnexpectedEOF},
		{"checksum", func(b []byte) []byte { b[len(b)-8] ^= 1; return b }, gzip.ErrChecksum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := mustNewDatabase(WithDatabaseKDBXVersion3())
			db.Credentials = NewPasswordCredentials("fixture")
			key, err := db.getTransformedKey()
			if err != nil {
				t.Fatal(err)
			}
			var blocks bytes.Buffer
			composeContentBlocks31(&blocks, tc.damage(bytes.Clone(compressed.Bytes())))
			plain := append(bytes.Clone(db.Header.FileHeaders.StreamStartBytes), blocks.Bytes()...)
			padding := 16 - len(plain)%16
			plain = append(plain, bytes.Repeat([]byte{byte(padding)}, padding)...)
			cipher, err := db.GetEncrypterManager(key)
			if err != nil {
				t.Fatal(err)
			}
			if err := decodeRawContent(db, cipher.Encrypt(plain), key); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
