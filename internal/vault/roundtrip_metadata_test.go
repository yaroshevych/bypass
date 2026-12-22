package vault

import (
	"context"
	"testing"
	"time"
)

func TestRoundtripHistory(t *testing.T) {
	p, c, d, b := nativeFixture(t)
	defer func() { d.Clear() }()
	dir := t.TempDir()
	apply := func(x Change) { applyFixtureChange(t, b, &d, c, x, dir) }
	apply(Change{Kind: AddEntry, GroupUUID: d.RootUUID, Values: map[string]string{"Title": "Example"}, PasswordChanged: true, Password: []byte("synthetic-old")})
	apply(Change{Kind: EditEntry, EntryUUID: d.Entries[0].UUID, PasswordChanged: true, Password: []byte("synthetic-new")})
	check := func(stage string, db *Database) {
		if len(db.Entries[0].History) != 1 || db.Entries[0].History[0].Get("Password") != "synthetic-old" {
			t.Errorf("%s: wrong historical password", stage)
		}
	}
	check("after edit", d)
	r, err := b.Open(context.Background(), p, c)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Clear()
	check("reopen", r)
	apply(Change{Kind: CreateGroup, GroupUUID: d.RootUUID, NewName: "Unrelated"})
	check("after group creation", d)
}
func TestRoundtripRotation(t *testing.T) {
	p, c, d, b := nativeFixture(t)
	old := time.Now().UTC().Truncate(time.Second).Add(-90 * 24 * time.Hour)
	stamp := *d.native.db.Content.Meta.MasterKeyChanged
	stamp.Time = old
	d.native.db.Content.Meta.MasterKeyChanged = &stamp
	dir := t.TempDir()
	applyFixtureChange(t, b, &d, c, Change{Kind: CreateGroup, GroupUUID: d.RootUUID, NewName: "Save baseline"}, dir)
	defer d.Clear()
	next := Credentials{Password: []byte("synthetic replacement master password")}
	defer next.Clear()
	updated, err := b.ChangeCredentials(context.Background(), d, c, next, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer updated.Clear()
	r, err := b.Open(context.Background(), p, next)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Clear()
	if !r.native.db.Content.Meta.MasterKeyChanged.Time.After(old) {
		t.Error("credential rotation retained old MasterKeyChanged")
	}
}
