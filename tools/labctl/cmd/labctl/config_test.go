package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDispatchErrors(t *testing.T) {
	t.Setenv("LABCTL_ROOT", t.TempDir())
	for _, args := range [][]string{{"config"}, {"config", "unknown"}, {"config", "--help"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), args, &stdout, &stderr)
			if code != 2 || stdout.Len() != 0 || stderr.String() != "Error: expected config apply, config plan, config migrate, config validate, config exec, config env or config compare-secret\n" {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestConfigHandlersRejectExtraArgumentsAndKeepHelpExitCode(t *testing.T) {
	t.Setenv("LABCTL_ROOT", t.TempDir())
	for _, command := range []string{"apply", "migrate", "validate"} {
		for _, argument := range []string{"unexpected", "--help"} {
			t.Run(command+"_"+argument, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				code := run(context.Background(), []string{"config", command, argument}, &stdout, &stderr)
				if code != 2 || stdout.Len() != 0 {
					t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
				}
				if argument == "--help" {
					if !strings.HasPrefix(stderr.String(), "Usage of labctl config "+command+":\n") {
						t.Fatalf("stderr = %q", stderr.String())
					}
				} else if stderr.Len() != 0 {
					t.Fatalf("extra positional argument should be rejected silently: %q", stderr.String())
				}
			})
		}
	}
}

func TestOfflineConfigHandlersAcceptShortConfigFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LABCTL_ROOT", dir)
	t.Setenv("PATH", dir)
	filename := filepath.Join(dir, "services.yaml")
	content := "services:\n - dev/httpbin:\n     state: down\n"
	if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		command string
		output  string
	}{
		{"migrate", "Services file already uses the flat format\n"},
		{"validate", "Docker services configuration is valid; Secret files not read\n"},
	} {
		t.Run(test.command, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"config", test.command, "-c", filename}, &stdout, &stderr)
			if code != 0 || stdout.String() != test.output || stderr.Len() != 0 {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
			}
			data, err := os.ReadFile(filename)
			if err != nil || string(data) != content {
				t.Fatalf("config changed: %q, err = %v", data, err)
			}
		})
	}
}
