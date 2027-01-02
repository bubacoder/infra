package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLITmpfs(t *testing.T) {
	output := filepath.Join(t.TempDir(), "manifest.yaml")
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/tmpfs.yaml", "--output", output}, &stderr); code != 0 {
		t.Fatalf("fixture failed (%d): %s", code, &stderr)
	}
	content, err := os.ReadFile(output)
	if err != nil || bytes.Count(content, []byte("medium: Memory")) != 2 || !bytes.Contains(content, []byte("sizeLimit: 4Mi")) {
		t.Fatal("memory mounts or explicit binary size lost")
	}
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		for _, value := range []string{"/scratch:mode=1777", "/scratch:size=1.5m", "/scratch:size=0", "/plain", "relative"} {
			args := append([]string{"--compose", "testdata/go/tmpfs.yaml", "--output", output, "--env", "SYNTHETIC_TMPFS=" + value}, extra...)
			if code := run(context.Background(), args, &stderr); code != 1 {
				t.Fatalf("unsupported/conflicting synthetic tmpfs %q must fail with exit 1: %d", value, code)
			}
			after, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(content, after) {
				t.Fatal("failed tmpfs conversion replaced existing output")
			}
		}
	}
}
