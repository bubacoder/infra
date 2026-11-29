package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLauncherRootOverridesWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"service", "config", "core/missing"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), filepath.Join(root, "docker", "core", "missing")) {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
}

func TestDirectBinaryFallsBackToWorkingDirectory(t *testing.T) {
	t.Setenv("LABCTL_ROOT", "")
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"service", "config", "core/missing"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), filepath.Join(root, "docker", "core", "missing")) {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
}

func TestKubernetesCLIRejectsImplicitTargetsAndMixedFlags(t *testing.T) {
	t.Setenv("LABCTL_ROOT", t.TempDir())
	for _, test := range []struct {
		args    []string
		code    int
		message string
	}{
		{[]string{"service", "up", "tools/demo", "--backend", "kubernetes"}, 1, "requires explicit"},
		{[]string{"service", "up", "tools/demo", "--backend", "unknown"}, 2, "--backend must"},
		{[]string{"service", "up", "tools/demo", "--context", "not-a-compose-option"}, 2, "--context is not supported"},
		{[]string{"service", "up", "tools/demo", "--backend", "kubernetes", "--pull-before-start"}, 2, "--pull-before-start is not supported"},
		{[]string{"service", "down", "tools/demo", "--backend", "kubernetes", "--konverter", "ignored"}, 2, "--konverter is not supported"},
		{[]string{"service", "logs", "tools/demo", "--backend", "kubernetes"}, 1, "supports only up and down"},
		{[]string{"config", "apply", "--backend", "kubernetes"}, 2, "flag provided but not defined"},
		{[]string{"service", "up", "tools/demo", "--backend", "kubernetes", "--env", "invalid"}, 2, "requires KEY=VALUE"},
		{[]string{"service", "up", "tools/demo", "--backend", "kubernetes", "--converter-config", ""}, 2, "requires a file"},
		{[]string{"service", "up", "tools/demo", "--timeout", "1s"}, 2, "--timeout is not supported"},
		{[]string{"service", "up", "tools/demo", "--backend", "kubernetes", "--timeout", "0s"}, 2, "--timeout must be positive"},
		{[]string{"service", "down", "tools/demo", "--backend", "kubernetes", "--timeout", "-1s"}, 2, "--timeout must be positive"},
		{[]string{"service", "down", "tools/demo", "--backend", "kubernetes", "--timeout", "invalid"}, 2, "invalid value"},
	} {
		t.Run(strings.Join(test.args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), test.args, &stdout, &stderr); code != test.code || !strings.Contains(stderr.String(), test.message) {
				t.Fatalf("code = %d, stderr = %q", code, stderr.String())
			}
		})
	}
}

func TestKubernetesTimeoutCleansPrivateState(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *"config view"*) printf '%s' '{"clusters":[{}],"contexts":[{}]}' ;;
  *) exec sleep 30 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LABCTL_ROOT", t.TempDir())
	for _, operation := range []string{"up", "down"} {
		t.Run(operation, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			args := []string{"service", operation, "tools/demo", "--backend", "kubernetes",
				"--kubeconfig", "unused", "--context", "test", "--state-dir", state, "--timeout", "100ms"}
			if operation == "up" {
				args = append(args, "--konverter", "unused")
			}
			var stdout, stderr bytes.Buffer
			start := time.Now()
			if code := run(context.Background(), args, &stdout, &stderr); code != 1 ||
				!strings.Contains(stderr.String(), "deadline exceeded") {
				t.Fatalf("code = %d, stderr = %q", code, stderr.String())
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("cancellation did not stop subprocess promptly")
			}
			entries, err := os.ReadDir(state)
			if err != nil || len(entries) != 0 {
				t.Fatalf("state directory entries = %v, error = %v", entries, err)
			}
		})
	}
}
