package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretListDoesNotReadValues(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	dir := filepath.Join(root, "config", "profiles", "example")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := "defaults:\n  secrets:\n    TOKEN: {file: missing}\nservices:\n  - core/demo:\n      secrets:\n        PASSWORD: {path: missing-password, composeSecret: password}\n"
	if err := os.WriteFile(filepath.Join(dir, "services.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"secret", "list", "--profile", "example"}, &out, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(out.String(), "defaults\tTOKEN\tenvironment") ||
		!strings.Contains(out.String(), "core/demo\tPASSWORD\tmount") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestSecretSetShowDelete(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	dir := filepath.Join(root, "config", "profiles", "example")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "services.yaml"), []byte("defaults:\n  secrets:\n    TOKEN: {file: secrets/token}\nservices: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("synthetic-value\n"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	old := os.Stdin
	os.Stdin = reader
	defer func() { os.Stdin = old; reader.Close() }()
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"secret", "set", "--profile", "example", "--defaults", "--stdin", "TOKEN"}, &out, &stderr); code != 0 {
		t.Fatalf("set: %d %s", code, stderr.String())
	}
	if out.Len() != 0 || stderr.Len() != 0 {
		t.Fatal("set emitted output")
	}
	if code := run(context.Background(), []string{"secret", "show", "--profile", "example", "--defaults", "TOKEN"}, &out, &stderr); code != 0 || out.String() != "synthetic-value" {
		t.Fatalf("show failed: %d %s", code, stderr.String())
	}
	out.Reset()
	if code := run(context.Background(), []string{"secret", "delete", "--profile", "example", "--defaults", "--yes", "TOKEN"}, &out, &stderr); code != 0 {
		t.Fatalf("delete: %d %s", code, stderr.String())
	}
}
