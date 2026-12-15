package konverter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceLoggingPolicy(t *testing.T) {
	service := func(name, policy, driver string) string {
		result := "  " + name + ":\n    image: example.invalid/app:1\n    logging: {driver: " + driver + ", options: {max-size: 1m, max-file: '1'}}\n"
		if policy != "" {
			result += "    x-kubernetes: {loggingPolicy: " + policy + "}\n"
		}
		return result
	}
	for _, tc := range []struct {
		name, compose, global string
		wantErr               bool
	}{
		{"both selected", service("first", "cluster", "json-file") + service("second", "cluster", "json-file"), "", false},
		{"only one selected", service("first", "cluster", "json-file") + service("second", "", "json-file"), "", true},
		{"local reject overrides global", service("first", "reject", "json-file"), "cluster", true},
		{"local cluster overrides global reject", service("first", "cluster", "json-file"), "reject", false},
		{"invalid policy", service("first", "other", "json-file"), "", true},
		{"unsupported driver", service("first", "cluster", "syslog"), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "compose.yaml")
			if err := os.WriteFile(path, []byte("name: demo\nservices:\n"+tc.compose), 0600); err != nil {
				t.Fatal(err)
			}
			result, err := Convert(context.Background(), Options{ComposeFile: path, LoggingPolicy: tc.global})
			if (err != nil) != tc.wantErr {
				t.Fatalf("conversion error = %v, want error %v", err, tc.wantErr)
			}
			if err == nil && !strings.Contains(strings.Join(result.Warnings, "\n"), "Docker json-file rotation options are not applied") {
				t.Fatal("missing logging approximation warning")
			}
		})
	}
}
