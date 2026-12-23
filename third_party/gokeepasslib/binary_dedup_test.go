package gokeepasslib

import (
	"bytes"
	"testing"
)

func TestKDBX3AddDoesNotConfuseStoredContentWithPlaintext(t *testing.T) {
	var binaries Binaries

	first := binaries.Add([]byte("hello"), WithKDBXv31Binary)
	storedFirst := bytes.Clone(first.Content)
	secondContent := bytes.Clone(first.Content)
	second := binaries.Add(secondContent, WithKDBXv31Binary)

	if second.ID == first.ID {
		t.Fatal("KDBX 3 Add reused an ID for different plaintext")
	}
	if len(binaries) != 2 {
		t.Fatalf("got %d binaries, want 2", len(binaries))
	}
	if !bytes.Equal(first.Content, storedFirst) {
		t.Fatal("adding the second attachment changed the first attachment")
	}

	got, err := second.GetContentBytes()
	if err != nil {
		t.Fatalf("decode second attachment: %v", err)
	}
	if !bytes.Equal(got, secondContent) {
		t.Fatalf("second attachment content = %x, want %x", got, secondContent)
	}
}

func TestKDBX4AddStillDeduplicatesRawContent(t *testing.T) {
	var binaries Binaries
	first := binaries.Add([]byte("hello"), WithKDBXv4Binary)
	second := binaries.Add([]byte("hello"), WithKDBXv4Binary)

	if second.ID != first.ID {
		t.Fatalf("duplicate KDBX 4 content got ID %d, want %d", second.ID, first.ID)
	}
	if len(binaries) != 1 {
		t.Fatalf("got %d binaries, want 1", len(binaries))
	}
}
