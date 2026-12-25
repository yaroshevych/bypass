package vault

import (
	"context"
	"path/filepath"
	"testing"

	gok "github.com/tobischo/gokeepasslib/v3"
)

func mustNewDatabase(options ...gok.DatabaseOption) *gok.Database {
	db, err := gok.NewDatabase(options...)
	if err != nil {
		panic(err)
	}
	return db
}

func mustNewGroup(options ...gok.GroupOption) gok.Group {
	group, err := gok.NewGroup(options...)
	if err != nil {
		panic(err)
	}
	return group
}

func mustNewEntry(options ...gok.EntryOption) gok.Entry {
	entry, err := gok.NewEntry(options...)
	if err != nil {
		panic(err)
	}
	return entry
}

func mustNewUUID() gok.UUID {
	uuid, err := gok.NewUUID()
	if err != nil {
		panic(err)
	}
	return uuid
}

func nativeFixture(t *testing.T) (string, Credentials, *Database, *NativeBackend) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "native-fixture.kdbx")
	creds := Credentials{Password: []byte("synthetic native fixture master")}
	backend := NewBackend()
	db, err := backend.CreateWithOptions(context.Background(), path, creds, CreateOptions{DecryptionTimeMS: 100})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(creds.Clear)
	t.Cleanup(db.Clear)
	return path, creds, db, backend
}

func applyFixtureChange(t *testing.T, backend *NativeBackend, db **Database, creds Credentials, change Change, backup string) {
	t.Helper()
	updated, err := backend.Apply(context.Background(), *db, creds, change, backup)
	if err != nil {
		t.Fatal(err)
	}
	(*db).TransferBackend(updated)
	(*db).Clear()
	*db = updated
}
