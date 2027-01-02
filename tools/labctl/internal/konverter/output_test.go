package konverter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathsAlias(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.yaml")
	other := filepath.Join(dir, "other.yaml")
	for _, path := range []string{input, other} {
		if err := os.WriteFile(path, []byte("same contents"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hardlink := filepath.Join(dir, "hardlink.yaml")
	if err := os.Link(input, hardlink); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(dir, "symlink.yaml")
	if err := os.Symlink(input, symlink); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.yaml")
	dangling := filepath.Join(dir, "dangling.yaml")
	if err := os.Symlink(missing, dangling); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		input  string
		output string
		want   bool
	}{
		{"same path", input, input, true},
		{"hardlink", input, hardlink, true},
		{"symlink", input, symlink, true},
		{"different files", input, other, false},
		{"missing input", missing, input, false},
		{"missing output", input, missing, false},
		{"dangling output", input, dangling, false},
		{"empty input", "", input, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pathsAlias(tc.input, tc.output); got != tc.want {
				t.Fatalf("pathsAlias = %v, want %v", got, tc.want)
			}
		})
	}
}
