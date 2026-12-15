package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIUDPHostname(t *testing.T) {
	output := filepath.Join(t.TempDir(), "manifest.yaml")
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/udp-hostname.yaml", "--output", output, "--publish-mode", "nodeport"}, &stderr); code != 0 {
		t.Fatalf("fixture failed (%d): %s", code, &stderr)
	}
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hostname: synthetic-internal", "hostname: synthetic-published", "protocol: UDP", "nodePort: 31053"} {
		if !bytes.Contains(content, []byte(want)) {
			t.Fatalf("missing translated %q", want)
		}
	}
	if !strings.Contains(stderr.String(), "Pod hostname only") {
		t.Fatal("hostname approximation must be diagnosed")
	}
	for _, field := range []string{"hostname: Invalid.Host", "ports: ['53:53/udp']"} {
		input := filepath.Join(t.TempDir(), "compose.yaml")
		if err := os.WriteFile(input, []byte("services:\n  worker:\n    image: busybox:1.37.0\n    "+field+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
			args := append([]string{"--compose", input, "--output", output, "--publish-mode", "nodeport"}, extra...)
			if code := run(context.Background(), args, &stderr); code != 1 {
				t.Fatalf("invalid settings must fail with exit 1: %d", code)
			}
			after, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(content, after) {
				t.Fatal("failed conversion replaced existing output")
			}
		}
	}
}
