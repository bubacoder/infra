package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIStatefulPolicies(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output.yaml")
	var stderr bytes.Buffer
	args := []string{"--compose", "testdata/go/stateful/compose.yaml", "--output", output, "--network-policy=none", "--init-service", "permissions", "--dependency-policy=app-retry", "--logging-policy=cluster", "--secret-map", "oauth=precreated/value", "--recreate-service", "database"}
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("stateful CLI failed (%d): %s", code, &stderr)
	}
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"initContainers:", "secretName: precreated", "type: Recreate", "medium: Memory", "enableServiceLinks: false"} {
		if !strings.Contains(string(content), expected) {
			t.Fatalf("missing stateful output field %s", expected)
		}
	}
	if strings.Contains(string(content), "kind: Secret\n") || strings.Contains(string(content), "must-not-be-read") {
		t.Fatal("secret source/value resource leaked into output")
	}
	for _, extra := range [][]string{{"--secret-map", "invalid"}, {"--secret-map", "oauth=secret/value"}, {"--dependency-policy=unknown"}, {"--logging-policy=unknown"}, {"--init-service", "permissions"}, {"--recreate-service", "unknown"}} {
		stderr.Reset()
		code := run(context.Background(), append(append([]string(nil), args...), extra...), &stderr)
		if code == 0 {
			t.Fatalf("invalid/repeated policy accepted: %v", extra)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(after, content) {
			t.Fatal("failed policy conversion replaced previous output")
		}
	}
}
