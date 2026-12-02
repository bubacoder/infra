package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigExecPassesOnlyRequestedValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	content := "services:\n  - dev/demo:\n      environment: {DEMO_EXEC_VALUE: selected}\n      secrets: {UNUSED: {file: missing}}\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEMO_EXEC_VALUE", "inherited")
	var out, stderr bytes.Buffer
	code := runConfigExec(context.Background(), dir, []string{
		"--config", path, "--stack", "dev/demo", "--name", "DEMO_EXEC_VALUE", "--",
		"sh", "-c", `test "$DEMO_EXEC_VALUE" = selected`,
	}, &out, &stderr)
	if code != 0 || out.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("unexpected result: code=%d stderr=%s", code, stderr.String())
	}
	code = runConfigExec(context.Background(), dir, []string{
		"--config", path, "--stack", "dev/demo", "--name", "UNUSED", "--", "sh", "-c", "exit 0",
	}, &out, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "invalid or unsafe") {
		t.Fatal("unreadable selected secret was accepted")
	}
}

func TestConfigExecDefaultsAndStackAreExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "services.yaml")
	if err := os.WriteFile(path, []byte("defaults:\n  environment: {DEMO_EXEC_VALUE: shared}\nservices:\n  - dev/demo:\n      environment: {DEMO_EXEC_VALUE: local}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := runConfigExec(context.Background(), dir, []string{"--config", path, "--defaults", "--name", "DEMO_EXEC_VALUE", "--", "sh", "-c", `test "$DEMO_EXEC_VALUE" = shared`}, &out, &stderr); code != 0 {
		t.Fatal("defaults handoff failed", stderr.String())
	}
	if code := runConfigExec(context.Background(), dir, []string{"--config", path, "--defaults", "--stack", "dev/demo", "--name", "DEMO_EXEC_VALUE", "--", "true"}, &out, &stderr); code != 2 {
		t.Fatal("mixed scope accepted")
	}
}
