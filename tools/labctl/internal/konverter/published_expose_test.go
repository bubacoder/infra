package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIPublishedAndExpose(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output.yaml")
	args := []string{"--compose", "testdata/go/published-and-expose.yaml", "--output", output, "--publish-mode", "nodeport"}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("kind: Service\n")) != 2 || !bytes.Contains(before, []byte("name: worker-published")) || bytes.Count(before, []byte("nodePort: 32222")) != 2 || bytes.Contains(before, []byte("nodePort: 2112")) {
		t.Fatal("incorrect published/internal split")
	}
	source, err := os.ReadFile(args[1])
	if err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(invalid, bytes.ReplaceAll(source, []byte("32222:2222"), []byte("2222:2222")), 0600); err != nil {
		t.Fatal(err)
	}
	args[1] = invalid
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
			t.Fatalf("invalid published port exit %d", code)
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("failure replaced existing manifests")
		}
	}
}
