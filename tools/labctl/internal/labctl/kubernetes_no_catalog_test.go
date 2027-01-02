package labctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestApplyDoesNotCreateCatalog(t *testing.T) {
	c, commands, options := kubeFixture(t)
	invokeKube(t, c, commands, options, "up")
	if _, err := os.Lstat(filepath.Join(options.StateDir, "catalog")); !os.IsNotExist(err) {
		t.Fatalf("apply must not create catalog state: %v", err)
	}
}

func TestApplyPreservesLegacyCatalog(t *testing.T) {
	c, commands, options := kubeFixture(t)
	path := filepath.Join(options.StateDir, "catalog", "tools", "demo.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "legacy recovery evidence"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	invokeKube(t, c, commands, options, "up")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != original {
		t.Fatalf("legacy record was modified: %v", err)
	}
}

func TestReceiptJSONValidationRemainsStrict(t *testing.T) {
	for _, value := range []string{
		`{"version":1,"version":1}`,
		`{"Version":1}`,
		`{"version":1,"unexpected":true}`,
		`{"version":1} {}`,
	} {
		if err := strictStateJSON([]byte(value), &stackReceipt{}); err == nil {
			t.Fatalf("invalid receipt JSON accepted: %s", value)
		}
	}
	if err := strictStateJSON([]byte(`{"version":1}`), &stackReceipt{}); err != nil {
		t.Fatal(err)
	}
}
