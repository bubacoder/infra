package compose

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInterpolatedPrivilegeRequiresBoolean(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "compose.yaml")
	put(t, filename, "services:\n  worker:\n    image: busybox\n    privileged: ${PRIVILEGED:-true}\n")
	for _, tc := range []struct {
		value string
		want  bool
		valid bool
	}{
		{"false", false, true},
		{"true", true, true},
		{"yes", false, false},
		{"", false, false},
	} {
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, Environment: map[string]string{"PRIVILEGED": tc.value}})
		if !tc.valid {
			// The :- default makes an empty value resolve to true.
			if tc.value == "" {
				if err != nil || !bundle.Project.Services["worker"].Privileged {
					t.Fatal("empty input must use the explicit true default")
				}
			} else if err == nil {
				t.Fatal("non-boolean privilege must be rejected")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bundle.Project.Services["worker"].Privileged != tc.want || bundle.Metadata.Privileged["worker"] != tc.want {
			t.Fatalf("privileged value or metadata mismatch for %q", tc.value)
		}
	}
}
