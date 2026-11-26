package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	} {
		t.Run(strings.Join(test.args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), test.args, &stdout, &stderr); code != test.code || !strings.Contains(stderr.String(), test.message) {
				t.Fatalf("code = %d, stderr = %q", code, stderr.String())
			}
		})
	}
}
