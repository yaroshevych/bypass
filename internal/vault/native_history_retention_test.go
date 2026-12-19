package vault

import (
	"context"
	"testing"

	gok "github.com/tobischo/gokeepasslib/v3"
)

func historyRetentionFixture(items, size int64) (*gok.Database, *gok.Entry) {
	db := gok.NewDatabase()
	db.Content.Meta.HistoryMaxItems = items
	db.Content.Meta.HistoryMaxSize = size
	entry := &gok.Entry{Histories: []gok.History{{Entries: []gok.Entry{
		{Values: []gok.ValueData{{Key: "Password", Value: gok.V{Content: "first"}}}},
		{Values: []gok.ValueData{{Key: "Password", Value: gok.V{Content: "second"}}}},
	}}}}
	return db, entry
}

func TestNativeHistoryRetentionItemLimit(t *testing.T) {
	db, entry := historyRetentionFixture(1, -1)
	if err := trimNativeHistory(db, entry); err != nil {
		t.Fatal(err)
	}
	if got := nativeHistoryCount(entry); got != 1 {
		t.Fatalf("history count = %d, want 1", got)
	}
	if got := entry.Histories[0].Entries[0].Values[0].Value.Content; got != "second" {
		t.Fatalf("oldest snapshot was not trimmed")
	}
}

func TestNativeHistoryRetentionPersistsItemLimit(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	defer func() { db.Clear() }()
	db.native.db.Content.Meta.HistoryMaxItems = 1
	backup := t.TempDir()
	apply := func(change Change) {
		applyFixtureChange(t, backend, &db, creds, change, backup)
	}
	apply(Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "History retention"}})
	entryID := db.Entries[0].UUID
	for _, title := range []string{"Second", "Third"} {
		apply(Change{Kind: EditEntry, EntryUUID: entryID, Values: map[string]string{"Title": title}})
	}
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	if len(reopened.Entries) != 1 {
		t.Fatal("edit lost the current entry")
	}
	if reopened.Entries[0].HistoryCount != 1 {
		t.Fatalf("persisted history count = %d, want 1", reopened.Entries[0].HistoryCount)
	}
}

func TestNativeHistoryRetentionSizeIncludesAttachments(t *testing.T) {
	db, entry := historyRetentionFixture(-1, 32)
	bin := db.AddBinary(make([]byte, 128))
	entry.Histories[0].Entries[0].Binaries = []gok.BinaryReference{bin.CreateReference("old.bin")}
	if err := trimNativeHistory(db, entry); err != nil {
		t.Fatal(err)
	}
	if got := nativeHistoryCount(entry); got != 1 {
		t.Fatalf("history count = %d, want one snapshot after oversized attachment is trimmed", got)
	}
}

func TestNativeHistoryRetentionZeroDisablesHistory(t *testing.T) {
	for _, limits := range [][2]int64{{0, -1}, {-1, 0}, {0, 0}} {
		db, entry := historyRetentionFixture(limits[0], limits[1])
		if err := trimNativeHistory(db, entry); err != nil {
			t.Fatalf("limits %v: %v", limits, err)
		}
		if got := nativeHistoryCount(entry); got != 0 {
			t.Errorf("limits %v retained %d snapshots, want none", limits, got)
		}
	}
}

func TestNativeHistoryRetentionNegativeLimitsAreUnspecified(t *testing.T) {
	db, entry := historyRetentionFixture(-1, -1)
	if err := trimNativeHistory(db, entry); err != nil {
		t.Fatal(err)
	}
	if got := nativeHistoryCount(entry); got != 2 {
		t.Fatalf("history count = %d, want 2", got)
	}
}

func nativeHistoryCount(entry *gok.Entry) int64 {
	var count int64
	for i := range entry.Histories {
		count += int64(len(entry.Histories[i].Entries))
	}
	return count
}
