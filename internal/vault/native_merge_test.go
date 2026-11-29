package vault

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeMergeMetadata(t *testing.T) {
	path, creds, db, backend := nativeFixture(t)
	backups := t.TempDir()
	apply := func(change Change) { applyFixtureChange(t, backend, &db, creds, change, backups) }
	apply(Change{Kind: AddEntry, GroupUUID: db.RootUUID, Values: map[string]string{"Title": "Original"}, PasswordChanged: true, Password: []byte("synthetic-first")})
	id := db.Entries[0].UUID
	// KDBX stores whole seconds. Age the fixture before saving the baseline.
	_, entry := findNativeEntry(db.native.db, id)
	old := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	entry.Times.LastModificationTime.Time = old
	entry.Times.LocationChanged.Time = old
	apply(Change{Kind: CreateGroup, GroupUUID: db.RootUUID, NewName: "Archive"})
	base, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	checkMerge := func(t *testing.T, recycled bool) {
		cli, err := exec.LookPath("keepassxc-cli")
		if err != nil {
			t.Skip("optional KeePassXC merge check")
		}
		dst := filepath.Join(t.TempDir(), "baseline.kdbx")
		if err := os.WriteFile(dst, base, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, cli, "merge", "-s", dst, path)
		cmd.Stdin = bytes.NewReader(append(bytes.Clone(creds.Password), '\n'))
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		merged, err := backend.Open(ctx, dst, creds)
		if err != nil {
			t.Fatal(err)
		}
		defer merged.Clear()
		if len(merged.Entries) != 1 || merged.Entries[0].Recycled != recycled {
			t.Fatal("merge lost entry location")
		}
		value, err := backend.ResolveField(ctx, merged, creds, id, "Password")
		defer clear(value)
		if err != nil || !bytes.Equal(value, []byte("synthetic-second")) {
			t.Fatal("merge lost password change")
		}
	}

	apply(Change{Kind: EditEntry, EntryUUID: id, PasswordChanged: true, Password: []byte("synthetic-second")})
	if !db.Entries[0].Modified.After(old) {
		t.Fatal("edit did not advance modification time")
	}
	t.Run("edit", func(t *testing.T) { checkMerge(t, false) })
	apply(Change{Kind: EditEntry, EntryUUID: id, Values: map[string]string{"Title": "Changed"}})
	apply(Change{Kind: DeleteEntry, EntryUUID: id})
	t.Run("recycle", func(t *testing.T) { checkMerge(t, true) })
	reopened, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Clear()
	_, entry = findNativeEntry(reopened.native.db, id)
	if entry == nil || !entry.Times.LocationChanged.Time.After(old) {
		t.Fatal("recycle did not advance location time")
	}
	if len(entry.Histories) != 1 || reopened.Entries[0].HistoryCount != 2 {
		t.Fatal("expected two versions in one history")
	}
	for _, snapshot := range reopened.Entries[0].History {
		if snapshot.UUID != id {
			t.Fatal("history lost entry identity")
		}
	}
	apply(Change{Kind: DeleteEntry, EntryUUID: id})
	deleted, err := backend.Open(context.Background(), path, creds)
	if err != nil {
		t.Fatal(err)
	}
	defer deleted.Clear()
	records := deleted.native.db.Content.Root.DeletedObjects
	if len(records) != 1 || uuidString(records[0].UUID) != id || records[0].DeletionTime == nil {
		t.Fatal("missing permanent deletion record")
	}
}
