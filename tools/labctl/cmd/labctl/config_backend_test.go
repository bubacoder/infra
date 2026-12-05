package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestBackendSelection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	for _, backend := range []string{"compose", "kubernetes"} {
		dir := filepath.Join(root, "config", "profiles", backend)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		manifest := "version: 1\nbackend: " + backend + "\nservices:\n  - tools/demo: {}\n"
		if err := os.WriteFile(filepath.Join(dir, "services.yaml"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	kube := filepath.Join(root, "config", "profiles", "kubernetes", "services.yaml")
	for _, test := range []struct {
		args []string
		code int
		text string
	}{
		{[]string{"config", "validate", "--config", kube}, 0, "Kubernetes services configuration is valid"},
		{[]string{"config", "apply", "--config", kube}, 1, "requires explicit --context"},
		{[]string{"config", "apply", "--config", kube, "--backend", "compose"}, 1, "conflicts"},
		{[]string{"config", "apply", "--config", kube, "--pull-before-start"}, 2, "not supported"},
		{[]string{"config", "validate", "--profile", "compose"}, 0, "Docker services configuration is valid"},
		{[]string{"config", "validate", "--profile", "kubernetes"}, 0, "Kubernetes services configuration is valid"},
		{[]string{"config", "validate", "--profile", "kubernetes", "--backend", "compose"}, 1, "conflicts"},
		{[]string{"config", "migrate", "--config", kube}, 0, "already uses the flat format"},
	} {
		var out, stderr bytes.Buffer
		code := run(context.Background(), test.args, &out, &stderr)
		if code != test.code || !strings.Contains(out.String()+stderr.String(), test.text) {
			t.Fatalf("%v: code %d, out %s, err %s", test.args, code, &out, &stderr)
		}
	}
	// With only one matching profile, no backend argument is required.
	unique := filepath.Join(root, "config", "profiles", "unique")
	if err := os.MkdirAll(unique, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(kube, filepath.Join(unique, "services.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"validate", "apply", "migrate"} {
		var out, stderr bytes.Buffer
		code := run(context.Background(), []string{"config", command, "--profile", "unique"}, &out, &stderr)
		if command == "apply" {
			if code != 1 || !strings.Contains(stderr.String(), "requires explicit --context") {
				t.Fatalf("implicit backend apply: %d %s", code, &stderr)
			}
		} else if code != 0 {
			t.Fatalf("%s: %d %s", command, code, &stderr)
		}
	}
}

func TestManifestBackendDispatchesKubernetesWithoutFlag(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LABCTL_ROOT", root)
	t.Setenv("PATH", root)
	marker := filepath.Join(root, "kubectl-invoked")
	t.Setenv("BACKEND_TEST_MARKER", marker)
	// This deliberately failing fake never reads a kubeconfig or contacts an API.
	if err := os.WriteFile(filepath.Join(root, "kubectl"), []byte("#!/bin/sh\nprintf invoked > \"$BACKEND_TEST_MARKER\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "services.yaml")
	if err := os.WriteFile(config, []byte("version: 1\nbackend: kubernetes\nservices:\n  - tools/demo: {state: down}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"config", "apply", "--config", config,
		"--kubeconfig", filepath.Join(root, "synthetic-kubeconfig"),
		"--context", "synthetic", "--state-dir", filepath.Join(root, "state"),
	}, &out, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "pin Kubernetes batch target") {
		t.Fatalf("unexpected result: %d %s", code, &stderr)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("Kubernetes backend was not invoked")
	}
}
