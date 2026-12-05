package vault

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativePublishRejectsLateConflictAndCancellation(t *testing.T) {
	for _, scenario := range []string{"external replacement", "cancelled save"} {
		t.Run(scenario, func(t *testing.T) {
			path, _, db, _ := nativeFixture(t)
			staged := filepath.Join(filepath.Dir(path), "staged.kdbx")
			if err := os.WriteFile(staged, []byte("candidate"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			want := ErrExternalChanged
			if scenario == "external replacement" {
				other, _, _, _ := nativeFixture(t)
				data, err := os.ReadFile(other)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
				want = ErrCanceled
			}
			before, err := Revision(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := publishNativeFile(ctx, staged, path, db.Revision); !errors.Is(err, want) {
				t.Fatalf("publish returned %v, want %v", err, want)
			}
			if after, err := Revision(path); err != nil || after != before {
				t.Fatal("failed publish replaced vault")
			}
		})
	}
}
