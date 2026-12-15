package labctl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter"
	"gopkg.in/yaml.v3"
)

func TestEmbeddedLoggingMigrationConversionContract(t *testing.T) {
	root := t.TempDir()
	stack := filepath.Join(root, "docker", "automation", "broker")
	if err := os.MkdirAll(filepath.Join(stack, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "services.yaml")
	compose := filepath.Join(stack, "broker.yaml")
	for name, content := range map[string]string{
		profile:                             "version: 1\nbackend: kubernetes\nservices:\n  - automation/broker:\n      applicationLogging: logging.yaml\n",
		filepath.Join(root, "logging.yaml"): "version: 1\nservices:\n  broker: {relayDisabled: true}\n",
		compose:                             "name: broker\nservices:\n  broker:\n    image: example.invalid/broker:1\n    volumes: ['./config:/etc/broker']\n    x-kubernetes:\n      applicationLogging: {relayDisabled: true}\n",
		filepath.Join(stack, "config", "broker.conf"): "persistence true\nlog_dest file /logs/broker.log\nlistener 1883\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := MigrateEmbeddedLogging(profile, filepath.Join(root, "docker"), []string{"automation/broker"}); err != nil {
		t.Fatalf("migration: %v", err)
	}
	result, err := konverter.Convert(context.Background(), konverter.Options{
		ComposeFile: compose,
	})
	if err != nil {
		t.Fatalf("conversion: %v", err)
	}
	if !bytes.Contains(result.Manifest, []byte("log-relay-")) {
		t.Fatal("migrated embedded logging was not applied by conversion")
	}
}

func TestMigrateEmbeddedLoggingLegacyAndAliases(t *testing.T) {
	for _, scenario := range []string{"nested", "alias"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			stack := filepath.Join(root, "docker", "storage", "webdav")
			if err := os.MkdirAll(stack, 0700); err != nil {
				t.Fatal(err)
			}
			profile := filepath.Join(root, "services.yaml")
			body := "  - storage:\n      - name: webdav\n        applicationLogging: logging.yaml\n"
			if scenario == "alias" {
				body = "  - storage/webdav:\n      applicationLogging: &policy logging.yaml\n      environment: {OTHER: *policy}\n"
			}
			for name, content := range map[string]string{
				profile:                             "version: 1\nbackend: kubernetes\nservices:\n" + body,
				filepath.Join(root, "logging.yaml"): "version: 1\nservices:\n  webdav: {relayDisabled: true}\n",
				filepath.Join(stack, "webdav.yaml"): "services:\n  webdav:\n    x-kubernetes:\n      applicationLogging: {relayDisabled: true}\n",
			} {
				if err := os.WriteFile(name, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(profile)
			_, err := MigrateEmbeddedLogging(profile, filepath.Join(root, "docker"), []string{"storage/webdav"})
			after, _ := os.ReadFile(profile)
			if scenario == "alias" && err != nil {
				if string(after) != string(before) {
					t.Fatal("rejected aliased migration changed the profile")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Services []map[string]struct {
					Environment map[string]string `yaml:"environment"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(after, &parsed); err != nil {
				t.Fatal(err)
			}
			if scenario == "alias" && parsed.Services[0]["storage/webdav"].Environment["OTHER"] != "logging.yaml" {
				t.Fatal("migration changed an unrelated alias")
			}
		})
	}
}

func TestMigrateEmbeddedLogging(t *testing.T) {
	root := t.TempDir()
	stack := filepath.Join(root, "docker", "storage", "webdav")
	if err := os.MkdirAll(stack, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "services.yaml")
	original := "version: 1\nbackend: kubernetes\nservices:\n  - storage/webdav:\n      applicationLogging: logging.yaml\n      environment:\n        SYNTHETIC: private-value\n"
	external := "version: 1\nservices:\n  webdav:\n    relayDisabled: true\n"
	compose := "services:\n  webdav:\n    image: example.invalid/test:1\n    x-kubernetes:\n      applicationLogging:\n        relayDisabled: true\n"
	for name, content := range map[string]string{
		profile: original, filepath.Join(root, "logging.yaml"): external, filepath.Join(stack, "webdav.yaml"): compose,
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ValidateKubernetesConfig(profile); err == nil {
		t.Fatal("legacy external logging must be rejected outside migration")
	}
	backup, err := MigrateEmbeddedLogging(profile, filepath.Join(root, "docker"), []string{"storage/webdav"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(backup)
	if err != nil || string(before) != original {
		t.Fatal("original profile was not preserved")
	}
	after, err := os.ReadFile(profile)
	if err != nil || strings.Contains(string(after), "embeddedApplicationLogging") ||
		strings.Contains(string(after), "applicationLogging: logging.yaml") || !strings.Contains(string(after), "private-value") {
		t.Fatal("profile transformation did not preserve unrelated settings")
	}
	if err := ValidateKubernetesConfig(profile); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateEmbeddedLoggingMismatchDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	stack := filepath.Join(root, "docker", "storage", "webdav")
	if err := os.MkdirAll(stack, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "services.yaml")
	original := "version: 1\nbackend: kubernetes\nservices:\n  - storage/webdav:\n      applicationLogging: logging.yaml\n"
	for name, content := range map[string]string{
		profile:                             original,
		filepath.Join(root, "logging.yaml"): "version: 1\nservices:\n  webdav:\n    relayDisabled: true\n",
		filepath.Join(stack, "webdav.yaml"): "services:\n  webdav:\n    x-kubernetes:\n      applicationLogging:\n        relayRunAsRoot: true\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	backup, err := MigrateEmbeddedLogging(profile, filepath.Join(root, "docker"), []string{"storage/webdav"})
	if err == nil || backup != "" {
		t.Fatal("mismatched policy was not rejected before backup")
	}
	after, err := os.ReadFile(profile)
	if err != nil || string(after) != original {
		t.Fatal("failed migration modified profile")
	}
}

func TestMigrateEmbeddedLoggingRejectsOldConsole(t *testing.T) {
	root := t.TempDir()
	stack := filepath.Join(root, "docker", "automation", "broker")
	if err := os.MkdirAll(stack, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(root, "services.yaml")
	original := "version: 1\nbackend: kubernetes\nservices:\n  - automation/broker:\n      applicationLogging: logging.yaml\n"
	policy := "{console: {adapter: mosquitto, target: /etc/broker.conf}}"
	for name, content := range map[string]string{
		profile:                             original,
		filepath.Join(root, "logging.yaml"): "version: 1\nservices:\n  broker: " + policy + "\n",
		filepath.Join(stack, "broker.yaml"): "services:\n  broker:\n    x-kubernetes:\n      applicationLogging: " + policy + "\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := MigrateEmbeddedLogging(profile, filepath.Join(root, "docker"), []string{"automation/broker"}); err == nil {
		t.Fatal("obsolete console adapter migration succeeded")
	}
	after, err := os.ReadFile(profile)
	if err != nil || string(after) != original {
		t.Fatal("rejected migration changed profile")
	}
}
