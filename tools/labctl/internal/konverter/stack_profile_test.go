package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackProfileCLI(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.yaml")
	var log bytes.Buffer
	args := []string{"--compose", "testdata/go/access/compose.yaml", "--config", "testdata/go/access/common.yaml", "--output", out}
	if code := run(context.Background(), args, &log); code != 0 {
		t.Fatalf("%d: %s", code, &log)
	}
	data, _ := os.ReadFile(out)
	for _, want := range []string{"kind: ServiceAccount", "kind: ClusterRole\n", "kind: ClusterRoleBinding", "serviceAccountName: access-"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %s", want)
		}
	}
	// Existing explicit configuration rejects overlap, including this new option.
	if _, err := loadCLIConfigs([]string{"testdata/go/access/common.yaml", "testdata/go/access/common.yaml"}); err == nil {
		t.Fatal("duplicate profile setting accepted")
	}
}

func TestStackProfileBoundary(t *testing.T) {
	for _, tc := range []struct{ name, profile, access string }{
		{"unknown-profile", "version: 1\naccess: access.yaml\nextra: true\n", "version: 1\nservices: {}\n"},
		{"unknown-access", "version: 1\naccess: access.yaml\n", "version: 1\nservices:\n  web:\n    arbitrary: true\n"},
		{"escape", "version: 1\naccess: ../access.yaml\n", ""},
		{"multiple", "version: 1\naccess: access.yaml\n---\nversion: 1\n", ""},
		{"empty", "", ""},
		{"oversize", strings.Repeat("x", 65537), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "kubernetes.yaml"), []byte(tc.profile), 0600)
			os.WriteFile(filepath.Join(dir, "access.yaml"), []byte(tc.access), 0600)
			_, _, err := loadStackProfile(filepath.Join(dir, "compose.yaml"), &stackProfileOptions{File: "kubernetes.yaml", Missing: "ignore"})
			if err == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
	dir := t.TempDir()
	options := &stackProfileOptions{File: "kubernetes.yaml", Missing: "ignore"}
	if _, _, err := loadStackProfile(filepath.Join(dir, "compose.yaml"), options); err != nil {
		t.Fatal(err)
	}
	options.Missing = "error"
	if _, _, err := loadStackProfile(filepath.Join(dir, "compose.yaml"), options); err == nil {
		t.Fatal("required profile absent")
	}
	options.Missing = "ignore"
	if err := os.Symlink(filepath.Join(t.TempDir(), "absent.yaml"), filepath.Join(dir, "kubernetes.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadStackProfile(filepath.Join(dir, "compose.yaml"), options); err == nil {
		t.Fatal("dangling/outside symlink ignored")
	}
}

func TestStackProfileInputCannotBeOutput(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"compose.yaml", "common.yaml", "kubernetes.yaml", "kubernetes-access.yaml"} {
		data, err := os.ReadFile("testdata/go/access/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"kubernetes.yaml", "kubernetes-access.yaml"} {
		path := filepath.Join(dir, name)
		before, _ := os.ReadFile(path)
		var log bytes.Buffer
		if code := run(context.Background(), []string{"--compose", filepath.Join(dir, "compose.yaml"), "--config", filepath.Join(dir, "common.yaml"), "--output", path}, &log); code == 0 {
			t.Fatal("overwrote input")
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Fatal("input modified")
		}
	}
}
