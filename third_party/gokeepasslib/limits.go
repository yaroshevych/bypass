package gokeepasslib

import (
	"fmt"
	"io"
)

// Limits for untrusted KDBX files. See Bypass CLI.md for compatibility details.
const (
	maxHeaderBytes           = 4 << 20
	maxHeaderFieldBytes      = 1 << 20
	maxContentBlockBytes     = 64 << 20
	maxDecodedBinaryBytes    = 64 << 20
	maxInnerHeaderFieldBytes = 64<<20 + 1
	maxDatabaseContentBytes  = 256 << 20
	maxKDFMemoryBytes        = 256 << 20
	maxKDFIterations         = 128
	maxKDFParallelism        = 32
	maxKDFMemoryWork         = uint64(4) << 30
	maxAESRounds             = 20000000
)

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
