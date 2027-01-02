package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func routineFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	t.Setenv("PATH", root)
	for _, directory := range []string{"config/profiles/colony", "config/profiles/k3s", "docker/tools/demo"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0700); err != nil {
			t.Fatal(err)
		}
	}
	compose := filepath.Join(root, "config/profiles/colony/services.yaml")
	kube := filepath.Join(root, "config/profiles/k3s/services.yaml")
	for path, content := range map[string]string{
		compose: "version: 1\nbackend: compose\nservices:\n  - tools/demo: {}\n",
		kube:    "version: 1\nbackend: kubernetes\nservices:\n  - tools/demo:\n      converterConfig: missing-converter.yaml\n      secrets: {TOKEN: {file: missing-secret}}\n",
		filepath.Join(root, "docker/tools/demo/demo.yaml"): "name: demo\nservices: {app: {image: synthetic}}\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root, compose, kube
}

func TestProfileAwareServiceCLI(t *testing.T) {
	root, compose, _ := routineFixture(t)
	marker := filepath.Join(root, "docker-call")
	t.Setenv("ROUTINE_TEST_MARKER", marker)
	// No real Docker or Kubernetes executable is reachable in this test.
	script := `#!/bin/sh
printf '%s\n' "$*" > "$ROUTINE_TEST_MARKER"
printf '%s\n' '[{"Name":"demo","Service":"app","State":"running","Health":"","Command":"synthetic-private-command"}]'
`
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, selector := range [][]string{{"--profile", "colony"}, {"--config", compose}} {
		var out, stderr bytes.Buffer
		args := append([]string{"service", "restart", "tools/demo"}, selector...)
		if code := run(context.Background(), args, &out, &stderr); code != 0 {
			t.Fatalf("%v: %d %s", args, code, &stderr)
		}
		data, err := os.ReadFile(marker)
		if err != nil || !strings.Contains(string(data), "restart") || strings.Contains(string(data), "up") {
			t.Fatal("wrong service operation")
		}
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"service", "status", "tools/demo", "--profile", "colony"}, &out, &stderr); code != 0 ||
		!strings.Contains(out.String(), `"containerCount": 1`) || strings.Contains(out.String(), "synthetic-private") {
		t.Fatalf("profile status: %d %s %s", code, &out, &stderr)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"service", "restart", "tools/unregistered", "--profile", "colony"}, &out, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "not registered") {
		t.Fatalf("unregistered stack: %d %s", code, &stderr)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unregistered stack executed Docker")
	}
}

func TestKubernetesProfileServiceSafetyCLI(t *testing.T) {
	root, _, _ := routineFixture(t)
	for _, test := range []struct {
		args    []string
		code    int
		message string
	}{
		{[]string{"service", "up", "tools/demo", "--profile", "k3s"}, 1, "requires explicit --context"},
		{[]string{"service", "status", "tools/demo", "--profile", "k3s"}, 1, "requires explicit --context"},
		{[]string{"service", "down", "tools/demo", "--profile", "k3s", "--converter-config", "extra.yaml"}, 2, "settings belong in the services file"},
		{[]string{"service", "up", "tools/demo", "--profile", "k3s", "--env", "TOKEN=synthetic"}, 2, "settings belong in the services file"},
		{[]string{"service", "status", "tools/demo", "--profile", "k3s", "--konverter", "ignored"}, 2, "flag provided but not defined"},
		{[]string{"service", "up", "tools/demo", "--profile", "k3s", "--backend", "compose"}, 2, "conflicts"},
		{[]string{"service", "up", "tools/demo", "--config", filepath.Join(root, "config/profiles/k3s/services.yaml"), "--backend", "compose"}, 2, "conflicts"},
		{[]string{"service", "up", "tools/demo", "--profile", "k3s", "--config", "other.yaml"}, 2, "mutually exclusive"},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), test.args, &out, &stderr); code != test.code ||
			!strings.Contains(stderr.String(), test.message) {
			t.Fatalf("%v: %d %s", test.args, code, &stderr)
		}
	}
}

func TestConfigPlanCLIIsOffline(t *testing.T) {
	root, _, _ := routineFixture(t)
	for _, args := range [][]string{
		{"config", "plan", "--profile", "colony", "--stack", "tools/demo", "--mode", "restart"},
		{"config", "plan", "--profile", "k3s", "--stack", "tools/demo", "--kubeconfig", "not-read", "--context", "explicit", "--state-dir", filepath.Join(root, "not-created")},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 0 || !strings.Contains(out.String(), `"liveChecks": false`) ||
			!strings.Contains(out.String(), `"secretValuesRead": false`) {
			t.Fatalf("%v: %d %s %s", args, code, &out, &stderr)
		}
		if strings.Contains(out.String(), "missing-secret") {
			t.Fatal("secret reference path printed")
		}
	}
	for _, args := range [][]string{
		{"config", "plan", "--profile", "k3s"},
		{"config", "plan", "--profile", "colony", "--convert"},
		{"config", "plan", "--profile", "colony", "--kubeconfig", "not-allowed"},
		{"config", "plan", "--profile", "k3s", "--konverter", "not-used"},
		{"config", "plan", "--profile", "colony", "--stack", "tools/unregistered"},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code == 0 || out.Len() != 0 {
			t.Fatalf("invalid plan accepted: %v: %d %s %s", args, code, &out, &stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "not-created")); !os.IsNotExist(err) {
		t.Fatal("plan created state")
	}
}

func TestKubernetesStatusTimeoutPreservesReceipt(t *testing.T) {
	root, _, _ := routineFixture(t)
	state := filepath.Join(root, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	// Target pinning times out before receipt decoding. The existing recovery
	// file must survive unchanged, even though its synthetic body is incomplete.
	receipt := filepath.Join(state, "receipts", "tools", "demo.json")
	if err := os.MkdirAll(filepath.Dir(receipt), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, []byte("retain-synthetic-recovery-state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "kubectl"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"service", "status", "tools/demo", "--profile", "k3s",
		"--kubeconfig", "explicit-synthetic", "--context", "explicit",
		"--state-dir", state, "--timeout", "20ms",
	}, &out, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "deadline exceeded") {
		t.Fatalf("status timeout: %d %s", code, &stderr)
	}
	data, err := os.ReadFile(receipt)
	if err != nil || string(data) != "retain-synthetic-recovery-state" {
		t.Fatal("timeout changed recovery state")
	}
	entries, err := os.ReadDir(state)
	if err != nil || len(entries) != 1 || entries[0].Name() != "receipts" {
		t.Fatal("timeout left lock or target snapshot")
	}
}

func TestComposeStatusTimeout(t *testing.T) {
	root, _, _ := routineFixture(t)
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"service", "status", "tools/demo", "--profile", "colony", "--timeout", "20ms"}, &out, &stderr); code != 1 {
		t.Fatalf("status timeout: %d %s", code, &stderr)
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"service", "status", "tools/demo", "--profile", "colony", "--timeout", "0s"}, &out, &stderr); code != 2 {
		t.Fatalf("invalid timeout: %d %s", code, &stderr)
	}
}
