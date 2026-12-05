package labctl

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalProfileAliasPreservesExistingPaths(t *testing.T) {
	for _, test := range []struct {
		name, existing string
		directory      bool
		wantError      bool
	}{
		{"absent", "", false, false},
		{"matching", "host/", false, false},
		{"other", "other", false, true},
		{"traversal spelling", "relay/../host", false, true},
		{"absolute", "/somewhere/host", false, true},
		{"real directory", "", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, "config", "profiles")
			writeFile(t, filepath.Join(base, "host", "services.yaml"), "backend: compose\nservices: []\n")
			link := filepath.Join(base, "localhost")
			if test.directory {
				if err := os.Mkdir(link, 0700); err != nil {
					t.Fatal(err)
				}
			} else if test.existing != "" {
				if err := os.Symlink(test.existing, link); err != nil {
					t.Fatal(err)
				}
			}
			c := New(root, "host", &recordedDocker{}, io.Discard, io.Discard)
			err := c.ApplyConfig(context.Background(), "", "", DockerOptions{})
			if (err != nil) != test.wantError {
				t.Fatalf("unexpected result: %v", err)
			}
			if test.directory {
				info, err := os.Lstat(link)
				if err != nil || !info.IsDir() {
					t.Fatal("existing directory changed")
				}
			} else {
				target, err := os.Readlink(link)
				if err != nil || (test.existing != "" && target != test.existing) {
					t.Fatal("existing alias changed")
				}
			}
		})
	}
}

func TestExplicitConfigNeverCreatesAlias(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "elsewhere", "host", "services.yaml")
	writeFile(t, path, "services: []\n")
	c := New(root, "host", &recordedDocker{}, io.Discard, io.Discard)
	if err := c.ApplyConfig(context.Background(), path, "", DockerOptions{SkipLocalhostLink: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "elsewhere", "localhost")); !os.IsNotExist(err) {
		t.Fatal("explicit config created an alias")
	}
}
