package widget

import (
	"reflect"
	"testing"

	"bypass/internal/run"
)

func TestFieldReferenceRoundTrip(t *testing.T) {
	got, err := FieldReference("/home/user/vault.kdbx", "Work/Cloud", "Item-1", "API_Key")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := run.ParseReference(got)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"home", "user", "vault.kdbx", "Work", "Cloud", "Item-1"}
	if !ref.Absolute || !reflect.DeepEqual(ref.Components, want) || ref.Field != "API_Key" {
		t.Fatalf("incorrect reference: %#v", ref)
	}
}

func TestFieldReferenceRejectsInvalidInput(t *testing.T) {
	for _, input := range []struct{ path, title, field string }{{"relative.kdbx", "item", "field"}, {"/vault.kdbx", "", "field"}, {"/vault.kdbx", "item", ""}, {"/vault.kdbx", "item", "bad\x00field"}, {"/my vault.kdbx", "item", "field"}, {"/vault.kdbx", "item name", "field"}, {"/vault.kdbx", "item", "API/Key"}} {
		if _, err := FieldReference(input.path, "", input.title, input.field); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
}

func TestRelativeFieldReferenceMatchesWidgetPath(t *testing.T) {
	for _, tc := range []struct{ group, title, field, want string }{
		{"", "Amazon", "Password", "bypass://Amazon#Password"},
		{"Work/Cloud", "Google-Cloud", "API_Token", "bypass://Work/Cloud/Google-Cloud#API_Token"},
	} {
		got, err := relativeFieldReference(tc.group, tc.title, tc.field)
		if err != nil || got != tc.want {
			t.Errorf("got %q, err %v; want %q", got, err, tc.want)
		}
	}
}
