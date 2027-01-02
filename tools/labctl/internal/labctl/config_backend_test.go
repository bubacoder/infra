package labctl

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

func TestConfigBackend(t *testing.T) {
	for _, test := range []struct {
		name, manifest, requested, want string
	}{
		{"legacy", "services: []\n", "", "compose"},
		{"legacy explicit Kubernetes", "services: []\n", "kubernetes", "kubernetes"},
		{"compose", "backend: compose\nservices: []\n", "", "compose"},
		{"kubernetes", "backend: kubernetes\nservices: []\n", "", "kubernetes"},
		{"matching assertion", "backend: kubernetes\n", "kubernetes", "kubernetes"},
		{"conflict", "backend: kubernetes\n", "compose", ""},
		{"unknown", "backend: synthetic-private-value\n", "", ""},
		{"null", "backend: null\n", "", ""},
		{"empty", "backend: ''\n", "", ""},
		{"mapping", "backend: {value: synthetic-private-value}\n", "", ""},
		{"duplicate", "backend: compose\nbackend: kubernetes\n", "", ""},
		{"root merge", "<<: {backend: kubernetes}\nservices: []\n", "", ""},
		{"duplicate nested", "backend: compose\ndefaults: {environment: {TOKEN: synthetic-private-value, TOKEN: other}}\n", "", ""},
		{"multiple documents", "backend: compose\n---\nbackend: kubernetes\n", "", ""},
		{"malformed", "backend: [synthetic-private-value\n", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "services.yaml")
			if err := os.WriteFile(path, []byte(test.manifest), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := ConfigBackend(path, test.requested)
			if test.want == "" {
				if err == nil || strings.Contains(err.Error(), "synthetic-private-value") {
					t.Fatalf("unsafe/missing error: %v", err)
				}
			} else if err != nil || got != test.want {
				t.Fatalf("got %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestConfigBackendRejectsRootMergeForExplicitBackend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.yaml")
	if err := os.WriteFile(path, []byte("<<: {backend: kubernetes}\nservices: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, requested := range []string{"", "compose", "kubernetes"} {
		if _, err := ConfigBackend(path, requested); err == nil || !strings.Contains(err.Error(), "merge") {
			t.Fatalf("backend %q did not reject root merge: %v", requested, err)
		}
	}
}

func TestBackendValidation(t *testing.T) {
	for _, backend := range []string{"compose", "kubernetes"} {
		t.Run(backend, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "services.yaml")
			manifest := "version: 1\nbackend: " + backend + "\nservices:\n  - tools/demo: {}\n"
			if err := os.WriteFile(path, []byte(manifest), 0600); err != nil {
				t.Fatal(err)
			}
			validate, other := ValidateDockerConfig, ValidateKubernetesConfig
			if backend == "kubernetes" {
				validate, other = other, validate
			}
			if err := validate(path); err != nil {
				t.Fatal(err)
			}
			if err := other(path); err == nil {
				t.Fatal("wrong backend accepted")
			}
		})
	}
}

func TestKubernetesValidationDoesNotReadInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.yaml")
	manifest := `version: 1
backend: kubernetes
defaults:
  converterConfig: nonexistent.yaml
  secrets:
    TOKEN: {file: nonexistent-secret}
services:
  - tools/demo: {}
`
	if err := os.WriteFile(path, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateKubernetesConfig(path); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(manifest, "tools/demo: {}", "tools/demo: {state: restart}", 1),
		strings.Replace(manifest, "converterConfig:", "unknownField:", 1),
		strings.Replace(manifest, "version: 1", "version: 2", 1),
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if err := ValidateKubernetesConfig(path); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestTrackedServicesExamples(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "config-example")
	for _, path := range []string{
		filepath.Join(root, "profiles", "docker-host", "services.yaml"),
		filepath.Join(root, "profiles", "local-core", "services.yaml"),
		filepath.Join(root, "profiles", "kubernetes", "services.yaml"),
	} {
		t.Run(path, func(t *testing.T) {
			backend, err := ConfigBackend(path, "")
			if err != nil {
				t.Fatal(err)
			}
			validate := ValidateDockerConfig
			if backend == "kubernetes" {
				validate = ValidateKubernetesConfig
			}
			if err := validate(path); err != nil {
				t.Fatal(err)
			}
		})
	}
}
