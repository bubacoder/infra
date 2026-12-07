package labctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretFileTrailingLineEnding(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"no newline", "secret", "secret"},
		{"single line LF", "secret\n", "secret"},
		{"single line CRLF", "secret\r\n", "secret"},
		{"multiline", "first\nsecond\n", "first\nsecond"},
		{"blank line preserved", "first\nsecond\n\n", "first\nsecond\n"},
		{"CRLF blank line preserved", "first\r\n\r\n", "first\r\n"},
		{"bare CR preserved", "secret\r", "secret\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "secret"), []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
			value, err := readSecretFile("secret", dir)
			if err != nil || string(value) != tc.want {
				t.Fatalf("unexpected normalized secret: %q, error: %v", value, err)
			}
		})
	}
}

func TestSecretFileSafety(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	write := func(data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte(" space \ninside\r\n"), 0600)
	value, err := readSecretFile("secret", dir)
	if err != nil || string(value) != " space \ninside" {
		t.Fatalf("unexpected valid secret result: %v", err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{"mode", []byte("valid"), 0644},
		{"empty", []byte("\r\n"), 0600},
		{"nul", []byte("a\x00b"), 0600},
		{"utf8", []byte{0xff}, 0600},
		{"large", []byte(strings.Repeat("x", maxSecretFileBytes+1)), 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.data, tc.mode)
			if _, err := readSecretFile("secret", dir); err == nil || strings.Contains(err.Error(), dir) {
				t.Fatal("expected redacted error")
			}
		})
	}
	write([]byte("valid"), 0400)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readSecretFile("link", dir); err == nil {
		t.Fatal("accepted symlink")
	}
	linkDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(dir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := readSecretFile("linkdir/secret", dir); err == nil {
		t.Fatal("accepted symlinked parent")
	}
}
