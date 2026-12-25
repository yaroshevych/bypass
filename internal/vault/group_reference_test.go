package vault

import (
	"reflect"
	"testing"
)

func TestGroupReferenceComponents(t *testing.T) {
	db := &Database{Groups: []Group{{UUID: "root", Name: "Passwords"}, {UUID: "folder", ParentUUID: "root", Name: "Passwords"}, {UUID: "work", ParentUUID: "folder", Name: "Work"}, {UUID: "slash", ParentUUID: "root", Name: "A/B"}, {UUID: "cycle", ParentUUID: "cycle", Name: "Cycle"}}}
	for _, tc := range []struct {
		id   string
		want []string
		ok   bool
	}{{"root", []string{}, true}, {"work", []string{"Passwords", "Work"}, true}, {"slash", []string{"A/B"}, true}, {"missing", nil, false}, {"cycle", nil, false}} {
		got, ok := GroupReferenceComponents(db, tc.id)
		if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("group %s: %v %v", tc.id, got, ok)
		}
	}
}
