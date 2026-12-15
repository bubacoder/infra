package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileSelectionAcrossConfigCommands(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	dir := filepath.Join(root, "config", "profiles", "sample")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "services.yaml"), []byte("defaults:\n  environment: {VALUE: demo}\n  secrets: {TOKEN: {file: token}}\nservices:\n  - dev/demo: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "config", "profiles", "localhost")
	if err := os.Symlink("sample", link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"config", "validate", "--profile", "sample"},
		{"config", "migrate", "--profile", "sample"},
		{"config", "env", "--profile", "localhost", "--defaults", "--name", "VALUE"},
		{"config", "exec", "--profile", "sample", "--defaults", "--name", "VALUE", "--", "true"},
		{"config", "compare-secret", "--profile", "sample", "--stack", "dev/demo", "--name", "TOKEN", "--file", filepath.Join(dir, "token")},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 0 {
			t.Fatalf("%v: code %d, stderr %s", args, code, stderr.String())
		}
	}
	kubeDir := filepath.Join(root, "config", "profiles", "kube")
	if err := os.MkdirAll(kubeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kubeDir, "services.yaml"), []byte("services: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var migrated, migrateErr bytes.Buffer
	if code := run(context.Background(), []string{"config", "migrate", "--backend", "kubernetes", "--profile", "kube"}, &migrated, &migrateErr); code != 0 {
		t.Fatalf("Kubernetes migrate: %d %s", code, migrateErr.String())
	}
	var missing, missingErr bytes.Buffer
	if code := run(context.Background(), []string{"config", "validate", "--profile", "missing"}, &missing, &missingErr); code != 1 {
		t.Fatalf("missing profile: %d %s", code, missingErr.String())
	}
	for _, args := range [][]string{
		{"config", "validate", "--profile", "../escape"},
		{"config", "env", "--profile", "", "--defaults"},
		{"config", "validate", "--profile", "sample", "--config", "other"},
		{"config", "env", "--profile", "sample", "--config", "other", "--defaults"},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 2 || out.Len() != 0 {
			t.Fatalf("%v: code %d, stderr %s", args, code, stderr.String())
		}
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"config", "apply", "--backend", "kubernetes", "--profile", "k3s"}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "cannot read services configuration") {
		t.Fatalf("Kubernetes safety: %d %s", code, stderr.String())
	}
}

func TestExternalLoggingFlagRejected(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"service", "up", "tools/example", "--application-logging", "obsolete.yaml"}, &out, &stderr); code == 0 {
		t.Fatal("obsolete external logging flag accepted")
	}
}

func TestLegacyNestedLoggingMigrationCLI(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	stack := filepath.Join(root, "docker", "storage", "webdav")
	if err := os.MkdirAll(stack, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "services.yaml")
	for path, content := range map[string]string{
		profile:                             "version: 1\nbackend: kubernetes\nservices:\n  - storage:\n      - name: webdav\n        applicationLogging: logging.yaml\n",
		filepath.Join(root, "logging.yaml"): "version: 1\nservices:\n  webdav: {relayDisabled: true}\n",
		filepath.Join(stack, "webdav.yaml"): "services:\n  webdav:\n    x-kubernetes:\n      applicationLogging: {relayDisabled: true}\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"config", "migrate", "--config", profile, "--embedded-logging-stack", "storage/webdav"}, &out, &stderr); code != 0 {
		t.Fatalf("migration failed: %d %s", code, stderr.String())
	}
	if code := run(context.Background(), []string{"config", "validate", "--config", profile}, &out, &stderr); code != 0 {
		t.Fatalf("migrated profile invalid: %d %s", code, stderr.String())
	}
}

func TestProfileApplyPreservesLocalhostLink(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	base := filepath.Join(root, "config", "profiles")
	for _, name := range []string{"local", "other"} {
		if err := os.MkdirAll(filepath.Join(base, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "other", "services.yaml"), []byte("services: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("local", filepath.Join(base, "localhost")); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"config", "apply", "--profile", "other"}, &out, &stderr); code != 0 {
		t.Fatalf("apply: %d %s", code, stderr.String())
	}
	target, err := os.Readlink(filepath.Join(base, "localhost"))
	if err != nil || target != "local" {
		t.Fatalf("link changed: %q, %v", target, err)
	}
}

func TestProfileDoesNotFallBackToLegacyPaths(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	for _, directory := range []string{"docker", "kubernetes"} {
		dir := filepath.Join(root, "config", directory, "legacy")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "services.yaml"), []byte("services: []\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"config", "validate", "--profile", "legacy"}, &out, &stderr); code == 0 {
		t.Fatal("selected legacy path")
	}
}

func TestExplicitConfigAtHostPathDoesNotAlterAlias(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, "config", "profiles")
	dir := filepath.Join(base, strings.ToLower(hostname))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "services.yaml")
	if err := os.WriteFile(config, []byte("backend: compose\nservices: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "localhost")
	if err := os.Symlink("other", link); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"config", "apply", "--config", config}, &out, &stderr); code != 0 {
		t.Fatalf("explicit apply: %d %s", code, &stderr)
	}
	if target, err := os.Readlink(link); err != nil || target != "other" {
		t.Fatal("explicit apply changed the alias")
	}
}
