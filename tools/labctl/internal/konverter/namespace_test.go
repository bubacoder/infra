package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNamespaceFromComposePath(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		dir, project, want string
	}{
		{"category/nested/worker", "worker", "category-nested-worker"},
		{"apps/reader", "reader", "apps-reader"},
		{"core/backup", "backup", "core-backup"},
		{"category/nested/file-server", "file-server", "category-nested-file-server"},
	} {
		dir := filepath.Join(root, tc.dir)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "compose.yaml")
		if err := os.WriteFile(file, []byte("name: example\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := namespaceFromComposePath(root, file, tc.project)
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %q, %v; want %q", tc.dir, got, err, tc.want)
		}
	}
	outside := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(outside, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := namespaceFromComposePath(root, outside, "app"); err == nil {
		t.Fatal("outside root accepted")
	}
	if err := os.Symlink(outside, filepath.Join(root, "apps/reader/escape.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := namespaceFromComposePath(root, filepath.Join(root, "apps/reader/escape.yaml"), "reader"); err == nil {
		t.Fatal("symlink escaping root accepted")
	}
	if _, err := namespaceFromComposePath(root, filepath.Join(root, "apps/reader/compose.yaml"), "other"); err == nil {
		t.Fatal("mismatched project accepted")
	}
	if err := os.MkdirAll(filepath.Join(root, "category-nested", "worker"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := namespaceFromComposePath(root, filepath.Join(root, "category/nested/worker/compose.yaml"), "worker"); err == nil {
		t.Fatal("ambiguous path accepted")
	}
}

func TestNamespaceConfigAndOverride(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "category", "nfs-example")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile("testdata/go/nfs.yaml")
	if err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(dir, "compose.yaml")
	common := filepath.Join(root, "common.yaml")
	app := filepath.Join(root, "app.yaml")
	out := filepath.Join(root, "out.yaml")
	for path, data := range map[string][]byte{
		compose: content,
		common:  []byte("version: 1\nnamespaceRoot: .\nnetworkPolicy: none\n"),
		app:     []byte("version: 1\nnamespace: explicit-name\n"),
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"--compose", compose, "--config", common}
	for _, tc := range []struct {
		extra []string
		want  string
	}{
		{nil, "category-nfs-example"},
		{[]string{"--config", app}, "explicit-name"},
	} {
		var stderr bytes.Buffer
		args := append(append(append([]string{}, base...), tc.extra...), "--output", out)
		if code := run(context.Background(), args, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, &stderr)
		}
		output, err := os.ReadFile(out)
		if err != nil || !bytes.Contains(output, []byte("name: "+tc.want)) {
			t.Fatalf("missing namespace %s: %v", tc.want, err)
		}
	}
}
