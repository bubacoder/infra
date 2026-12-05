package labctl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerManifestEnvironmentAndSecrets(t *testing.T) {
	root := t.TempDir()
	host := filepath.Join(root, "config", "profiles", "host")
	writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "services:\n  demo:\n    image: example.invalid/demo\n")
	if err := os.MkdirAll(filepath.Join(host, "secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(host, "secrets", "password"), []byte("synthetic-$'credential\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(host, "services.yaml"), `version: 1
defaults:
  environment:
    COMMON: shared
    OVERRIDE: old
services:
  - tools/demo:
      environment:
        OVERRIDE: new
      secrets:
        PASSWORD: {file: secrets/password}
`)
	docker := &recordedDocker{}
	var out, stderr bytes.Buffer
	c := New(root, "host", docker, &out, &stderr)
	for _, single := range []bool{false, true} {
		var err error
		if single {
			err = c.Service(context.Background(), "up", "tools/demo", DockerOptions{})
		} else {
			err = c.ApplyConfig(context.Background(), "", "", DockerOptions{})
		}
		if err != nil {
			t.Fatal(err)
		}
		inv := docker.invocations[len(docker.invocations)-1]
		if inv.Env["COMMON"] != "shared" || inv.Env["OVERRIDE"] != "new" || inv.Env["PASSWORD"] != "synthetic-$'credential" {
			t.Fatal("unexpected child environment")
		}
		if strings.Contains(strings.Join(inv.Args, " "), "synthetic-") || strings.Contains(out.String()+stderr.String(), "synthetic-") {
			t.Fatal("credential exposed through arguments or labctl output")
		}
	}
}

func TestDockerSettingsRejectConflictAndUnsafeSecrets(t *testing.T) {
	root := t.TempDir()
	base := dockerSettings{}
	per := dockerSettings{Environment: map[string]string{"PASSWORD": "not-secret"}, Secrets: map[string]secretFileReference{"PASSWORD": {File: "missing"}}}
	if _, err := resolveDockerSettings(root, base, per); err == nil {
		t.Fatal("environment/secret collision accepted")
	}
	unsafe := filepath.Join(root, "secret")
	if err := os.WriteFile(unsafe, []byte("private-test-value"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := resolveDockerSettings(root, dockerSettings{}, dockerSettings{Secrets: map[string]secretFileReference{"PASSWORD": {File: unsafe}}})
	if err == nil || strings.Contains(err.Error(), unsafe) || strings.Contains(err.Error(), "private-test-value") {
		t.Fatal("unsafe secret file accepted or exposed")
	}
}

func TestDockerPerStackSettingsOverrideDefaultsAcrossTypes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("synthetic-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	base := dockerSettings{Environment: map[string]string{"A": "base"}, Secrets: map[string]secretFileReference{"B": {File: "secret"}}}
	stack := dockerSettings{Environment: map[string]string{"B": "local"}, Secrets: map[string]secretFileReference{"A": {File: "secret"}}}
	values, err := resolveDockerSettings(dir, base, stack)
	if err != nil || values["A"] != "synthetic-secret" || values["B"] != "local" {
		t.Fatal("per-stack settings did not override defaults")
	}
	secrets := dockerSecretValues(values, base, stack)
	if len(secrets) != 1 || secrets[0] != "synthetic-secret" {
		t.Fatal("secret masking did not follow the effective settings")
	}
}

func TestDockerEnvironmentReferencesUseMergedSettings(t *testing.T) {
	defaults := dockerSettings{Environment: map[string]string{
		"STORAGE_LOCAL":   "/mnt/storage",
		"STORAGE_MEDIA":   "${STORAGE_LOCAL}/media",
		"STORAGE_LIBRARY": "${STORAGE_MEDIA}/books",
	}}
	stack := dockerSettings{Environment: map[string]string{"STORAGE_LOCAL": "/other"}}
	values, err := resolveDockerSettings(t.TempDir(), defaults, stack)
	if err != nil || values["STORAGE_MEDIA"] != "/other/media" || values["STORAGE_LIBRARY"] != "/other/media/books" {
		t.Fatal("references did not resolve using per-stack overrides")
	}
}

func TestDockerEnvironmentReferencesFailClosed(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"missing":     {"A": "${MISSING}/data"},
		"cycle":       {"A": "${B}", "B": "${A}"},
		"self":        {"A": "${A}"},
		"secret":      {"A": "${TOKEN}"},
		"unsupported": {"A": "${OTHER:-default}"},
		"unclosed":    {"A": "${OTHER"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := expandDockerEnvironment(values, map[string]secretFileReference{"TOKEN": {File: "unused"}})
			if err == nil {
				t.Fatal("invalid reference accepted")
			}
		})
	}
}

func TestDockerBatchSecretPreflight(t *testing.T) {
	root := t.TempDir()
	host := filepath.Join(root, "config", "profiles", "host")
	writeFile(t, filepath.Join(host, "services.yaml"), `services:
  - tools/first: {}
  - tools/second:
      secrets:
        PASSWORD: {file: missing}
`)
	docker := &recordedDocker{}
	c := New(root, "host", docker, &bytes.Buffer{}, &bytes.Buffer{})
	if err := c.ApplyConfig(context.Background(), "", "", DockerOptions{}); err == nil || len(docker.invocations) != 0 {
		t.Fatal("batch did not stop before Docker")
	}
}

func TestResolveDockerVariablesIsSelective(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, `defaults:
  environment: {ROOT: /base, DERIVED: '${ROOT}/child'}
  secrets: {UNUSED: {file: missing}}
services:
  - dev/demo:
      environment: {ROOT: /override}
      secrets: {TOKEN: {file: token}}
`)
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("synthetic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	values, err := ResolveDockerVariables(path, "dev/demo", []string{"DERIVED", "TOKEN"})
	if err != nil || values["DERIVED"] != "/override/child" || values["TOKEN"] != "synthetic" || len(values) != 2 {
		t.Fatal("selective resolution failed", err)
	}
	for _, test := range []struct {
		stack string
		names []string
	}{
		{"dev/missing", []string{"TOKEN"}},
		{"dev/demo", []string{"UNUSED"}},
		{"dev/demo", []string{"MISSING"}},
	} {
		if _, err := ResolveDockerVariables(path, test.stack, test.names); err == nil {
			t.Fatal("invalid selection accepted")
		}
	}
}

func TestCompareDockerVariableFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "services:\n  - dev/demo:\n      secrets: {TOKEN: {file: token}}\n")
	for name, value := range map[string]string{"token": "synthetic\n", "same": "synthetic", "other": "different"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		file string
		want bool
	}{
		{"same", true}, {"other", false},
	} {
		got, err := CompareDockerVariableFile(path, "dev/demo", "TOKEN", tt.file)
		if err != nil || got != tt.want {
			t.Fatalf("comparison result: %v, %v", got, err)
		}
	}
	if _, err := CompareDockerVariableFile(path, "dev/demo", "TOKEN", "missing"); err == nil {
		t.Fatal("missing comparison file accepted")
	}
}

func TestResolveDockerDefaultsIgnoresStackOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	writeFile(t, path, "defaults:\n  environment: {NAME: shared}\nservices:\n  - dev/demo:\n      environment: {NAME: local}\n")
	values, err := ResolveDockerDefaults(path, []string{"NAME"})
	if err != nil || values["NAME"] != "shared" {
		t.Fatal("defaults resolution included stack overrides", err)
	}
}
