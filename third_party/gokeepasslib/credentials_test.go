package gokeepasslib

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/tobischo/argon2"
)

func TestCryptAESKey(t *testing.T) {
	cases := []struct {
		title     string
		masterKey []byte
		seed      []byte
		rounds    uint64

		expectedResult []byte
		expectedError  error
	}{
		{
			title:     "example 1",
			masterKey: []byte("8ee89711330c1ccf39a2e65ad12bbd7d"),
			seed:      []byte("a25ca73c7189e2a2ca5acf2088b57e28"),
			rounds:    6000,

			expectedResult: []byte{
				0x2f, 0xfa, 0x2c, 0x11, 0xeb, 0x4a, 0xcc, 0xe3,
				0x45, 0xd9, 0x9b, 0x53, 0xab, 0x4b, 0x71, 0x9c,
				0xbe, 0x3a, 0x8c, 0x80, 0x99, 0x6f, 0xc7, 0xae,
				0xb5, 0xde, 0x76, 0xef, 0x3e, 0x4c, 0x2d, 0x57,
			},
		},
		{
			title:     "example 2",
			masterKey: []byte("553295e4b848bee781c30a0c86a5b731"),
			seed:      []byte("7ce5fcd046004c9f93dea6b3c2effd72"),
			rounds:    3000,

			expectedResult: []byte{
				0xb4, 0xc7, 0x2d, 0x05, 0x81, 0xf4, 0x0a, 0x2f,
				0xc7, 0x50, 0x57, 0x4f, 0x52, 0x4e, 0x5a, 0x12,
				0x35, 0x36, 0x85, 0x17, 0x5e, 0xd7, 0x54, 0x48,
				0x95, 0x8b, 0x3e, 0xfe, 0x37, 0x62, 0xde, 0x24,
			},
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			result, err := cryptAESKey(c.masterKey, c.seed, c.rounds)

			if !bytes.Equal(result, c.expectedResult) {
				t.Errorf("Received % X, expected % X", result, c.expectedResult)
			}

			if !reflect.DeepEqual(err, c.expectedError) {
				t.Errorf("Received %v, expected %v", err, c.expectedError)
			}
		})
	}
}

func BenchmarkCryptAESKey(b *testing.B) {
	cases := []struct {
		title     string
		masterKey []byte
		seed      []byte
		rounds    uint64

		expectedResult []byte
		expectedError  error
	}{
		{
			title:     "example 1",
			masterKey: []byte("8ee89711330c1ccf39a2e65ad12bbd7d"),
			seed:      []byte("a25ca73c7189e2a2ca5acf2088b57e28"),
			rounds:    6000,
		},
		{
			title:     "example 2",
			masterKey: []byte("553295e4b848bee781c30a0c86a5b731"),
			seed:      []byte("7ce5fcd046004c9f93dea6b3c2effd72"),
			rounds:    3000,
		},
		{
			title:     "example 3",
			masterKey: []byte("553295e4b848bee781c30a0c86a5b731"),
			seed:      []byte("7ce5fcd046004c9f93dea6b3c2effd72"),
			rounds:    12000,
		},
	}

	for _, c := range cases {
		b.Run(c.title, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, err := cryptAESKey(c.masterKey, c.seed, c.rounds)
				if err != nil {
					fmt.Printf("error: %v", err)
				}
			}
		})
	}
}

func TestBuildTransformedKeyCorrupted(t *testing.T) {
	cases := []struct {
		title         string
		kdfParameters *KdfParameters
	}{
		{
			title: "missing kdf parameters",
		},
		{
			title: "argon2 without iterations",
			kdfParameters: &KdfParameters{
				UUID:        KdfArgon2,
				Memory:      1024 * 1024,
				Parallelism: 2,
			},
		},
		{
			title: "argon2 without parallelism",
			kdfParameters: &KdfParameters{
				UUID:       KdfArgon2,
				Memory:     1024 * 1024,
				Iterations: 2,
			},
		},
		{
			title: "argon2id without iterations",
			kdfParameters: &KdfParameters{
				UUID:        KdfArgon2id,
				Memory:      1024 * 1024,
				Parallelism: 2,
			},
		},
		{
			title: "argon2id without parallelism",
			kdfParameters: &KdfParameters{
				UUID:       KdfArgon2id,
				Memory:     1024 * 1024,
				Iterations: 2,
			},
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			db := mustNewDatabase(WithDatabaseKDBXVersion4())
			db.Credentials = NewPasswordCredentials(examplePassword)
			db.Header.FileHeaders.KdfParameters = c.kdfParameters

			_, err := db.getTransformedKey()
			if !errors.Is(err, ErrCorruptedDatabase) {
				t.Fatalf("Received error '%v', expected '%v'", err, ErrCorruptedDatabase)
			}
		})
	}
}

func TestBuildTransformedKeyKdfs(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion4())
	db.Credentials = NewPasswordCredentials(examplePassword)

	compositeKey, err := db.Credentials.buildCompositeKey()
	if err != nil {
		t.Fatalf("Failed to build composite key: %v", err)
	}

	params := *db.Header.FileHeaders.KdfParameters
	params.Memory = 64 * 1024 // Keep the test fast
	params.Rounds = 1000

	salt := params.Salt[:]
	iterations := uint32(params.Iterations)
	parallelism := uint8(params.Parallelism)
	memory := uint32(params.Memory) / 1024

	aesKey, err := cryptAESKey(compositeKey, salt, params.Rounds)
	if err != nil {
		t.Fatalf("Failed to build AES key: %v", err)
	}

	cases := []struct {
		title       string
		uuid        []byte
		expectedKey []byte
	}{
		{
			title:       "argon2d",
			uuid:        KdfArgon2,
			expectedKey: argon2.DKey(compositeKey, salt, iterations, memory, parallelism, 32),
		},
		{
			title:       "argon2id",
			uuid:        KdfArgon2id,
			expectedKey: argon2.IDKey(compositeKey, salt, iterations, memory, parallelism, 32),
		},
		{
			title:       "aes kdf (KeePass)",
			uuid:        KdfAES3,
			expectedKey: aesKey[:],
		},
		{
			title:       "aes kdf (KeePassXC)",
			uuid:        KdfAES4,
			expectedKey: aesKey[:],
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			kdfParams := params
			kdfParams.UUID = c.uuid
			db.Header.FileHeaders.KdfParameters = &kdfParams

			key, err := db.getTransformedKey()
			if err != nil {
				t.Fatalf("Failed to build transformed key: %v", err)
			}

			if !bytes.Equal(key, c.expectedKey) {
				t.Errorf("Expected key %x, received %x", c.expectedKey, key)
			}
		})
	}

	t.Run("argon2d and argon2id differ", func(t *testing.T) {
		if bytes.Equal(cases[0].expectedKey, cases[1].expectedKey) {
			t.Fatal("Expected argon2d and argon2id to derive different keys")
		}
	})

	t.Run("unknown kdf", func(t *testing.T) {
		kdfParams := params
		kdfParams.UUID = []byte{
			0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77,
			0x88, 0x99, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF,
		}
		db.Header.FileHeaders.KdfParameters = &kdfParams

		_, err := db.getTransformedKey()
		if !errors.Is(err, ErrUnsupportedKdf) {
			t.Fatalf("Received error '%v', expected '%v'", err, ErrUnsupportedKdf)
		}
	})
}

func TestArgon2idEncodeDecode(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion4())
	db.Credentials = NewPasswordCredentials(examplePassword)
	db.Header.FileHeaders.KdfParameters.UUID = KdfArgon2id
	db.Header.FileHeaders.KdfParameters.Memory = 64 * 1024 // Keep the test fast

	if err := db.LockProtectedEntries(); err != nil {
		t.Fatalf("Failed to lock entries: %v", err)
	}

	var buffer bytes.Buffer
	if err := NewEncoder(&buffer).Encode(db); err != nil {
		t.Fatalf("Failed to encode database: %v", err)
	}

	decoded := mustNewDatabase()
	decoded.Credentials = NewPasswordCredentials(examplePassword)
	if err := NewDecoder(bytes.NewReader(buffer.Bytes())).Decode(decoded); err != nil {
		t.Fatalf("Failed to decode database: %v", err)
	}

	if !bytes.Equal(decoded.Header.FileHeaders.KdfParameters.UUID, KdfArgon2id) {
		t.Errorf(
			"Expected KDF %X, received %X",
			KdfArgon2id,
			decoded.Header.FileHeaders.KdfParameters.UUID,
		)
	}
}
