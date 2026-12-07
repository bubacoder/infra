package labctl

import (
	"path/filepath"
	"testing"
)

func TestKubernetesHelperVariables(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "version: 1\nbackend: kubernetes\ndefaults:\n  environment: {MYDOMAIN: example.invalid}\nservices:\n  - tools/demo:\n      helperSecrets:\n        TOKEN: {file: token}\n        UNUSED: {file: nonexistent}\n")
	writeFile(t, filepath.Join(dir, "token"), "synthetic-token")
	values, err := ResolveKubernetesVariables(path, "tools/demo", []string{"MYDOMAIN", "TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	if values["MYDOMAIN"] != "example.invalid" || values["TOKEN"] != "synthetic-token" || len(values) != 2 {
		t.Fatal("only requested settings should be resolved")
	}
	if _, err := ResolveKubernetesVariables(path, "tools/absent", []string{"MYDOMAIN"}); err == nil {
		t.Fatal("unregistered stack accepted")
	}
}
