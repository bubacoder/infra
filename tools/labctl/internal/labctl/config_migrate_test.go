package labctl

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServicesMigrationPreservesSettingsCommentsAndOrder(t *testing.T) {
	for _, prefix := range []string{"", "version: 1\ndefaults:\n  clusterEnvPath: env\n"} {
		input := []byte(prefix + `# operator deployment order
services:
  # shared platform
  - core:
      - name: first # required before the rest
        state: "down"
        note: Keep offline
  - media/video:
      - name: second
        state: up
`)
		converted, changed, err := flattenServicesYAML(input)
		if err != nil || !changed {
			t.Fatalf("changed %v, err %v", changed, err)
		}
		for _, value := range []string{"# operator deployment order", "# shared platform", "# required before the rest", `state: "down"`, "note: Keep offline", "core/first:", "media/video/second:"} {
			if !strings.Contains(string(converted), value) {
				t.Fatalf("lost %q:\n%s", value, converted)
			}
		}
		if strings.Index(string(converted), "core/first:") > strings.Index(string(converted), "media/video/second:") {
			t.Fatal("order changed")
		}
		again, changed, err := flattenServicesYAML(converted)
		if err != nil || changed || !bytes.Equal(again, converted) {
			t.Fatal("migration not idempotent")
		}
	}
}

func TestServicesMigrationKeepsKubernetesOverrides(t *testing.T) {
	input := []byte(`version: 1
defaults:
  converterConfig: common.yaml
services:
  - dev:
      - name: httpbin
        converterConfig: httpbin.yaml
        environment:
          TIMEZONE: UTC
`)
	output, changed, err := flattenServicesYAML(input)
	if err != nil || !changed {
		t.Fatal(err)
	}
	var config kubernetesServicesConfig
	if err := decodeServicesYAML(output, &config); err != nil {
		t.Fatal(err)
	}
	entry := config.Services[0]["dev/httpbin"]
	if config.Defaults.ConverterConfig != "common.yaml" ||
		entry.Settings.ConverterConfig != "httpbin.yaml" ||
		entry.Settings.Environment["TIMEZONE"] != "UTC" {
		t.Fatal("settings changed")
	}
}

func TestServicesMigrationPreservesLegacyMappingLineComment(t *testing.T) {
	input := []byte("services:\n  - core: # category comment\n      - {name: demo, state: up} # mapping comment\n      - name: other # name comment\n        state: up\n")
	output, changed, err := flattenServicesYAML(input)
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	for _, comment := range []string{"# category comment", "# mapping comment", "# name comment"} {
		if !strings.Contains(string(output), comment) {
			t.Fatalf("lost %s:\n%s", comment, output)
		}
	}
}

func TestServicesFileMigrationBacksUpAndValidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.yaml")
	original := []byte("services:\n - core:\n   - name: demo\n     state: up\n")
	if err := os.WriteFile(path, original, 0640); err != nil {
		t.Fatal(err)
	}
	backup, err := MigrateServicesConfig(path)
	if err != nil || backup == "" {
		t.Fatal(err)
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, original) {
		t.Fatal("backup changed input")
	}
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("backup not private")
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatal("source permissions changed")
	}
	if _, err := loadServicesConfig(path); err != nil {
		t.Fatal(err)
	}
	if backup, err := MigrateServicesConfig(path); err != nil || backup != "" {
		t.Fatal("repeat migration changed source")
	}
}

func TestDockerFlatConfigRejectsMalformedBatchBeforeOperations(t *testing.T) {
	for _, content := range []string{
		"services:\n - core:\n   - name: demo\n",
		"services:\n - core/demo: {}\n - core/demo: {}\n",
		"services:\n - core/demo: {}\n   core/other: {}\n",
		"services:\n - core/demo:\n     name: obsolete\n",
		"services:\n - core/demo:\n     state: up\n     state: down\n",
		"services:\n - core/demo: {}\n - core/other:\n     state: unsupported\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "services.yaml")
		writeFile(t, path, content)
		docker := &recordedDocker{}
		c := New(dir, "host", docker, io.Discard, io.Discard)
		if err := c.ApplyConfig(context.Background(), path, "", DockerOptions{}); err == nil {
			t.Fatal("invalid file accepted")
		}
		if len(docker.invocations) != 0 {
			t.Fatal("invalid file invoked Docker")
		}
	}
}

func TestServicesMigrationFailurePreservesSource(t *testing.T) {
	for _, content := range []string{
		"services:\n - core:\n   - name: demo\n   - name: demo\n",
		"services:\n - core:\n   - name: demo\n     state: up\n     state: down\n",
		"services:\n - core:\n   - name: demo\n     unexpected: synthetic\n",
		"services:\n - core: []\n",
		"services:\n - core:\n   - name: demo\n     state: unsupported\n",
		"defaults:\n  secrets:\n    TOKEN:\n      file: ''\nservices:\n - core:\n   - name: demo\n",
		"version: 1\ndefaults:\n  loggingPolicy: invalid\nservices:\n - core:\n   - name: demo\n",
		"version: 1\nservices:\n - core:\n   - name: demo\n     dependencyPolicy: invalid\n",
		"version: 1\nservices:\n - core:\n   - name: demo\n     loggingPolicy: cluster\n     state: restart\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "services.yaml")
		writeFile(t, path, content)
		if _, err := MigrateServicesConfig(path); err == nil {
			t.Fatal("invalid source migrated")
		}
		current, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(current) != content {
			t.Fatal("failed migration changed source")
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 {
			t.Fatal("failed validation created files")
		}
	}
}
