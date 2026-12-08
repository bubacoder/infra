package labctl

import (
	"path/filepath"
	"testing"
)

func TestSecretDeclarations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "version: 1\nbackend: kubernetes\ndefaults:\n  secrets:\n    COMMON: {file: secrets/common}\nservices:\n  - core/demo:\n      secrets:\n        MOUNT: {path: secrets/mounted, composeSecret: mounted}\n      helperSecrets:\n        HELPER: {file: secrets/helper}\n")
	entries, err := SecretDeclarations(path, "kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[0].Name != "HELPER" || entries[0].Kind != "helper" ||
		entries[1].Name != "MOUNT" || entries[1].Kind != "mount" ||
		entries[2].Name != "COMMON" || entries[2].Scope != "defaults" {
		t.Fatalf("unexpected declarations: %#v", entries)
	}
}
