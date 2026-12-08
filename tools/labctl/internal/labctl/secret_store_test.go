//go:build linux

package labctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSecretStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "defaults:\n  secrets:\n    TOKEN: {file: secrets/app/token}\nservices: []\n")
	store, err := OpenSecretStore(path, "compose")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put("defaults", "UNKNOWN", []byte("value"), false); err == nil {
		t.Fatal("undeclared secret accepted")
	}
	if err := store.Put("defaults", "TOKEN", []byte("value\n\n"), false); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "secrets", "app", "token"))
	if err != nil || string(stored) != "value\n\n" {
		t.Fatalf("secret store changed supplied bytes: %q, %v", stored, err)
	}
	value, err := store.Read("defaults", "TOKEN")
	if err != nil || string(value) != "value\n" {
		t.Fatalf("unexpected normalized value: %q, %v", value, err)
	}
	info, err := os.Stat(filepath.Join(dir, "secrets", "app", "token"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("secret file must be private")
	}
	if err := store.Put("defaults", "TOKEN", []byte("new"), false); err == nil {
		t.Fatal("replacement without approval accepted")
	}
	if err := store.Put("defaults", "TOKEN", []byte("new"), true); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("defaults", "TOKEN"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read("defaults", "TOKEN"); err == nil {
		t.Fatal("deleted secret still readable")
	}
}

func TestSecretStoreRefusesSharedAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "defaults:\n  secrets:\n    FIRST: {file: secret}\n    SECOND: {file: ./secret}\nservices: []\n")
	store, err := OpenSecretStore(path, "compose")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put("defaults", "FIRST", []byte("value"), false); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("defaults", "FIRST"); err == nil {
		t.Fatal("deleted a shared secret")
	}
	if err := os.Remove(filepath.Join(dir, "secret")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(dir, "secret")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put("defaults", "FIRST", []byte("value"), true); err == nil {
		t.Fatal("replaced a symlink")
	}
}
