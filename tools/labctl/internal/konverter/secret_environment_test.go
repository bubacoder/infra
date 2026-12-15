package konverter

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretEnvironmentReference(t *testing.T) {
	dir := replacementFixture(t)
	compose := filepath.Join(dir, "compose.yaml")
	data, err := os.ReadFile(compose)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "    image:", "    environment:\n      SIGNING_KEY: ${MISSING_SECRET:?must not be interpolated}\n    image:", 1))
	if err := os.WriteFile(compose, data, 0600); err != nil {
		t.Fatal(err)
	}
	profile := "version: 1\nsecretEnvironment:\n  dashboard:\n    SIGNING_KEY:\n      name: signing-secret\n      key: value\n"
	if err := os.WriteFile(filepath.Join(dir, "kubernetes.yaml"), []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatalf("%d: %s", code, log)
	}
	out, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SIGNING_KEY", "secretKeyRef:", "signing-secret"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(string(out), "MISSING_SECRET") || strings.Contains(string(out), "must not be interpolated") {
		t.Fatal("Compose secret expression leaked")
	}
	for _, invalid := range []string{
		"version: 1\nsecretEnvironment:\n  missing:\n    SIGNING_KEY: {name: signing-secret, key: value}\n",
		"version: 1\nsecretEnvironment:\n  dashboard:\n    SIGNING_KEY: {name: invalid/name, key: value}\n",
		"version: 1\nsecretEnvironment:\n  dashboard:\n    SIGNING_KEY: {name: signing-secret, key: value, extra: no}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "kubernetes.yaml"), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _ := runReplacement(t, dir, output); code == 0 {
			t.Fatal("invalid reference accepted")
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(out, after) {
			t.Fatal("invalid reference changed output")
		}
	}
}

func TestConfigSecretEnvironmentReference(t *testing.T) {
	dir := replacementFixture(t)
	compose := filepath.Join(dir, "compose.yaml")
	data, err := os.ReadFile(compose)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "    image:", "    environment:\n      SIGNING_KEY: ${MISSING_SECRET:?not-needed}\n    image:", 1))
	if err := os.WriteFile(compose, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "common.yaml"), []byte("version: 1\nsecretEnvironment:\n  dashboard:\n    SIGNING_KEY: {name: dashboard-credentials, key: SIGNING_KEY}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatalf("%d: %s", code, log)
	}
	out, err := os.ReadFile(output)
	if err != nil || !strings.Contains(string(out), "dashboard-credentials") || strings.Contains(string(out), "MISSING_SECRET") {
		t.Fatal("config-based Secret reference missing or interpolation leaked")
	}
}

func TestProfileOmitsEnvironmentBeforeInterpolation(t *testing.T) {
	dir := replacementFixture(t)
	compose := filepath.Join(dir, "compose.yaml")
	data, err := os.ReadFile(compose)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "    image:", "    environment:\n      DISABLED_OAUTH: ${MISSING_SECRET:?not-needed}\n    image:", 1))
	if err := os.WriteFile(compose, data, 0600); err != nil {
		t.Fatal(err)
	}
	profile := "version: 1\nomitEnvironment:\n  dashboard: [DISABLED_OAUTH]\n"
	if err := os.WriteFile(filepath.Join(dir, "kubernetes.yaml"), []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 || !strings.Contains(log, "explicit-omission") {
		t.Fatalf("%d: %s", code, log)
	}
	before, err := os.ReadFile(output)
	if err != nil || strings.Contains(string(before), "DISABLED_OAUTH") || strings.Contains(string(before), "MISSING_SECRET") {
		t.Fatal("omitted environment appeared in output")
	}
	for _, invalid := range []string{
		"version: 1\nomitEnvironment:\n  dashboard: [MISSING]\n",
		"version: 1\nomitEnvironment:\n  dashboard: [DISABLED_OAUTH, DISABLED_OAUTH]\n",
		"version: 1\nomitEnvironment:\n  missing: [DISABLED_OAUTH]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, "kubernetes.yaml"), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _ := runReplacement(t, dir, output); code == 0 {
			t.Fatal("invalid omission accepted")
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("invalid omission modified output")
		}
	}
}
