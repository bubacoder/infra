package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigEnvNeverReadsSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	content := "defaults:\n  environment: {BASE: shared, OVERRIDE: before, HIDDEN: visible}\n  secrets: {TOKEN: {file: missing}}\nservices:\n  - dev/demo:\n      environment: {OVERRIDE: after, EXPANDED: '${BASE}/path'}\n      secrets: {HIDDEN: {file: missing}}\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := runConfigEnv(dir, []string{"--config", path, "--stack", "dev/demo"}, &out, &stderr); code != 0 {
		t.Fatalf("code %d: %s", code, stderr.String())
	}
	var values map[string]string
	if err := json.Unmarshal(out.Bytes(), &values); err != nil || len(values) != 3 || values["OVERRIDE"] != "after" || values["EXPANDED"] != "shared/path" {
		t.Fatalf("unexpected environment: %v, %v", values, err)
	}
	for _, args := range [][]string{
		{"--config", path, "--stack", "dev/demo", "--name", "TOKEN"},
		{"--config", path, "--stack", "dev/demo", "--name", "HIDDEN"},
		{"--config", path, "--defaults", "--name", "MISSING"},
		{"--config", path, "--stack", "missing/stack"},
	} {
		out.Reset()
		stderr.Reset()
		if code := runConfigEnv(dir, args, &out, &stderr); code != 1 || out.Len() != 0 {
			t.Fatalf("unsafe or missing value accepted: %v", args)
		}
	}
	out.Reset()
	stderr.Reset()
	if code := runConfigEnv(dir, []string{"--config", path, "--defaults", "--name", "OVERRIDE"}, &out, &stderr); code != 0 || !strings.Contains(out.String(), `"before"`) {
		t.Fatalf("defaults selection failed: %s", stderr.String())
	}
	if code := runConfigEnv(dir, []string{"--config", path, "--defaults", "--stack", "dev/demo"}, &out, &stderr); code != 2 {
		t.Fatal("mixed scope accepted")
	}
}
