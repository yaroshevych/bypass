package gokeepasslib

import (
	"bytes"
	"encoding/xml"
	"errors"
	"testing"

	w "github.com/tobischo/gokeepasslib/v3/wrappers"
)

func TestGroupUnmarshalPropagatesChildErrors(t *testing.T) {
	cases := []struct {
		title   string
		xmlData string
	}{
		{
			// A child that genuinely cannot be parsed must surface an error
			// instead of being silently dropped, which would corrupt all
			// later protected values
			title:   "unparseable child",
			xmlData: "<Group><Entry><IconID>x</IconID></Entry></Group>",
		},
		{
			// Reading a token used to only stop at io.EOF, while the xml
			// decoder keeps returning a syntax error once it hit one,
			// which turned malformed input into an endless loop
			title:   "malformed xml",
			xmlData: "<Group><Entry></Group>",
		},
		{
			title:   "unparseable element of a child group",
			xmlData: "<Group><Group><IconID>x</IconID></Group></Group>",
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			var g Group

			if err := xml.Unmarshal([]byte(c.xmlData), &g); err == nil {
				t.Errorf("Expected an error, received nil")
			}
		})
	}

	// Unknown elements have to stay ignored, so that files written by a newer
	// version of KeePass can still be read
	var g Group
	if err := xml.Unmarshal(
		[]byte("<Group><Name>a</Name><SomethingNew>x</SomethingNew></Group>"),
		&g,
	); err != nil {
		t.Errorf("Expected unknown elements to be ignored, received: %s", err)
	}
}

func TestBinaryGetContentBytes(t *testing.T) {
	protected := w.NewBoolWrapper(true)

	cases := []struct {
		title    string
		binary   Binary
		expected []byte
	}{
		{
			// The decoded length has to be used, a padded base64 value would
			// otherwise return trailing zero bytes
			title:    "uncompressed base64 content with padding",
			binary:   Binary{Content: []byte("SGVsbG8=")},
			expected: []byte("Hello"),
		},
		{
			title:    "uncompressed base64 content without padding",
			binary:   Binary{Content: []byte("SGVsbG8xMg==")},
			expected: []byte("Hello12"),
		},
		{
			// KeePass ignores the Compressed flag of a protected binary
			title: "protected content is never compressed",
			binary: Binary{
				Content:    []byte("SGVsbG8="),
				Compressed: w.NewBoolWrapper(true),
				Protected:  &protected,
			},
			expected: []byte("Hello"),
		},
	}

	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			data, err := c.binary.GetContentBytes()
			if err != nil {
				t.Fatalf("Failed to get content bytes: %s", err)
			}

			if !bytes.Equal(data, c.expected) {
				t.Errorf("Expected % x, received % x", c.expected, data)
			}
		})
	}
}

func TestProtectedBinaryInvalidContent(t *testing.T) {
	protected := w.NewBoolWrapper(true)

	newDatabase := func() *Database {
		db := mustNewDatabase()
		db.Credentials = NewPasswordCredentials(password)
		db.Content.Meta.Binaries = Binaries{
			{
				ID:        0,
				Content:   []byte("this is not base64!"),
				Protected: &protected,
			},
		}

		return db
	}

	// Locking or unlocking content which is not valid base64 has to fail
	// instead of skipping the binary, which would take the wrong amount of
	// bytes from the inner stream cipher and corrupt every protected value
	// that follows it
	if err := newDatabase().UnlockProtectedEntries(); !errors.Is(err, ErrInvalidProtectedBinary) {
		t.Errorf("Expected an ErrInvalidProtectedBinary while unlocking, received %v", err)
	}

	if err := newDatabase().LockProtectedEntries(); !errors.Is(err, ErrInvalidProtectedBinary) {
		t.Errorf("Expected an ErrInvalidProtectedBinary while locking, received %v", err)
	}
}

// TestUnprotectedBinariesKeepNoProtectedAttribute ensures that binaries which
// are not stream protected are written without a Protected attribute

func TestProtectedKDBX3BinaryAndPasswordRoundTrip(t *testing.T) {
	db := mustNewDatabase(WithDatabaseKDBXVersion3())
	db.Credentials = NewPasswordCredentials("fixture")
	protected := w.NewBoolWrapper(true)
	binary := Binary{ID: 0, Protected: &protected, Compressed: w.NewBoolWrapper(false)}
	payload := []byte("synthetic protected attachment")
	if err := binary.SetContent(payload); err != nil {
		t.Fatal(err)
	}
	db.Content.Meta.Binaries = Binaries{binary}
	entry := mustNewEntry()
	entry.Values = append(entry.Values, ValueData{Key: "Password", Value: V{Content: "synthetic protected password", Protected: protected}})
	entry.Binaries = []BinaryReference{binary.CreateReference("file")}
	db.Content.Root.Groups[0].Entries = []Entry{entry}
	if err := db.LockProtectedEntries(); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	if err := NewEncoder(&file).Encode(db); err != nil {
		t.Fatal(err)
	}
	reopened := mustNewDatabase()
	reopened.Credentials = NewPasswordCredentials("fixture")
	if err := NewDecoder(bytes.NewReader(file.Bytes())).Decode(reopened); err != nil {
		t.Fatal(err)
	}
	if err := reopened.UnlockProtectedEntries(); err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Content.Meta.Binaries[0].GetContentBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) || reopened.Content.Root.Groups[0].Entries[0].GetPassword() != "synthetic protected password" {
		t.Fatal("protected binary or subsequent password changed")
	}
}
