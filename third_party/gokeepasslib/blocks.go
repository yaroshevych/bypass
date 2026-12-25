package gokeepasslib

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Block size of 1MB - https://keepass.info/help/kb/kdbx_4.html#dataauth
const blockSplitRate = 1048576
const maxContentBlockBytes = 64 << 20
const maxInnerHeaderFieldBytes = 64<<20 + 1
const maxDatabaseContentBytes = 256 << 20

func readBounded(r io.Reader, limit int64, description string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", description, limit)
	}
	return data, nil
}

var (
	errHMACVerificationFailed = errors.New("failed to verify HMAC")
)

type BlockHMACBuilder struct {
	baseKey []byte
}

func NewBlockHMACBuilder(masterSeed []byte, transformedKey []byte) *BlockHMACBuilder {
	keyBuilder := sha512.New()
	keyBuilder.Write(masterSeed)
	keyBuilder.Write(transformedKey)
	keyBuilder.Write([]byte{0x01})
	baseKey := keyBuilder.Sum(nil)

	return &BlockHMACBuilder{
		baseKey: baseKey,
	}
}

func (b *BlockHMACBuilder) BuildHMAC(index uint64, length uint32, data []byte) []byte {
	blockKeyBuilder := sha512.New()
	binary.Write(blockKeyBuilder, binary.LittleEndian, index)
	blockKeyBuilder.Write(b.baseKey)
	blockKey := blockKeyBuilder.Sum(nil)

	mac := hmac.New(sha256.New, blockKey)
	binary.Write(mac, binary.LittleEndian, index)
	binary.Write(mac, binary.LittleEndian, length)
	mac.Write(data)
	return mac.Sum(nil)
}

// decomposeContentBlocks4 decodes the content data block by block (Kdbx v4)
// Used to extract data blocks from the entire content
func decomposeContentBlocks4(
	r io.Reader,
	masterSeed []byte,
	transformedKey []byte,
) ([]byte, error) {
	content, err := readBounded(r, maxDatabaseContentBytes, "KDBX4 content")
	if err != nil {
		return nil, err
	}
	hmacBuilder := NewBlockHMACBuilder(masterSeed, transformedKey)
	var decoded []byte
	for index, offset := uint64(0), 0; ; index++ {
		if len(content)-offset < 36 {
			return nil, fmt.Errorf("KDBX4 block %d: %w", index, io.ErrUnexpectedEOF)
		}
		blockHMAC := content[offset : offset+32]
		length := binary.LittleEndian.Uint32(content[offset+32 : offset+36])
		offset += 36
		if length > maxContentBlockBytes {
			return nil, fmt.Errorf("KDBX4 block %d: length %d exceeds limit", index, length)
		}
		if uint64(length) > uint64(len(content)-offset) {
			return nil, fmt.Errorf("KDBX4 block %d: %w", index, io.ErrUnexpectedEOF)
		}
		data := content[offset : offset+int(length)]
		if subtle.ConstantTimeCompare(hmacBuilder.BuildHMAC(index, length, data), blockHMAC) == 0 {
			return nil, fmt.Errorf("%w for block %d", errHMACVerificationFailed, index)
		}
		if length == 0 {
			return decoded, nil
		}
		decoded = append(decoded, data...)
		offset += int(length)
	}
}

// decomposeContentBlocks31 decodes the content data block by block (Kdbx v3.1)
// Used to extract data blocks from the entire content
func decomposeContentBlocks31(r io.Reader) ([]byte, error) {
	content, err := readBounded(r, maxDatabaseContentBytes, "KDBX3 content")
	if err != nil {
		return nil, err
	}
	var decoded []byte
	for index, offset := uint32(0), 0; ; index++ {
		if len(content)-offset < 40 {
			return nil, fmt.Errorf("KDBX3 block %d: %w", index, io.ErrUnexpectedEOF)
		}
		blockIndex := binary.LittleEndian.Uint32(content[offset : offset+4])
		hash := content[offset+4 : offset+36]
		length := binary.LittleEndian.Uint32(content[offset+36 : offset+40])
		offset += 40
		if blockIndex != index {
			return nil, fmt.Errorf("KDBX3 block %d: invalid index %d", index, blockIndex)
		}
		if length == 0 {
			if !bytes.Equal(hash, make([]byte, sha256.Size)) {
				return nil, fmt.Errorf("KDBX3 block %d: invalid terminator hash", index)
			}
			return decoded, nil
		}
		if length > maxContentBlockBytes {
			return nil, fmt.Errorf("KDBX3 block %d: length %d exceeds limit", index, length)
		}
		if uint64(length) > uint64(len(content)-offset) {
			return nil, fmt.Errorf("KDBX3 block %d: %w", index, io.ErrUnexpectedEOF)
		}
		data := content[offset : offset+int(length)]
		sum := sha256.Sum256(data)
		if !bytes.Equal(hash, sum[:]) {
			return nil, fmt.Errorf("KDBX3 block %d: hash mismatch", index)
		}
		decoded = append(decoded, data...)
		offset += int(length)
		if index == ^uint32(0) {
			return nil, errors.New("KDBX3 block index overflow")
		}
	}
}

// composeContentBlocks4 composes every content block into a HMAC-LENGTH-DATA block scheme (Kdbx v4)
func composeContentBlocks4(
	w io.Writer,
	contentData []byte,
	masterSeed []byte,
	transformedKey []byte,
) {
	hmacBuilder := NewBlockHMACBuilder(masterSeed, transformedKey)

	var offset int
	var endOffset int
	var index = uint64(0)
	for {
		remainingLength := len(contentData[offset:])

		if remainingLength >= blockSplitRate {
			endOffset = offset + blockSplitRate
		} else {
			endOffset = offset + remainingLength
		}

		length := endOffset - offset
		data := make([]byte, length)
		copy(data, contentData[offset:endOffset])
		uLength := uint32(length)

		blockHMAC := hmacBuilder.BuildHMAC(index, uLength, data)

		w.Write(blockHMAC)
		binary.Write(w, binary.LittleEndian, uLength)
		w.Write(data)

		offset = endOffset

		if length == 0 {
			break
		}

		index++
	}
	binary.Write(w, binary.LittleEndian, [32]byte{})
	binary.Write(w, binary.LittleEndian, uint32(0))
}

// composeBlocks31 composes every content block
// into a INDEX-SHA-LENGTH-DATA block scheme (Kdbx v3.1)
func composeContentBlocks31(w io.Writer, contentData []byte) {
	index := uint32(0)
	offset := 0
	for offset < len(contentData) {
		var hash [32]byte
		var length uint32
		end := offset + blockSplitRate
		if end > len(contentData) {
			end = len(contentData)
		}
		data := contentData[offset:end]

		length = uint32(len(data))
		hash = sha256.Sum256(data)

		binary.Write(w, binary.LittleEndian, index)
		binary.Write(w, binary.LittleEndian, hash)
		binary.Write(w, binary.LittleEndian, length)
		binary.Write(w, binary.LittleEndian, data)
		index++
		offset = end
	}
	binary.Write(w, binary.LittleEndian, index)
	binary.Write(w, binary.LittleEndian, [32]byte{})
	binary.Write(w, binary.LittleEndian, uint32(0))
}
