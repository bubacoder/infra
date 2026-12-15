package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLILongTmpfs(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output.yaml")
	args := []string{"--compose", "testdata/go/tmpfs-long.yaml", "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("medium: Memory")) != 3 || !bytes.Contains(stderr.Bytes(), []byte("container restarts")) {
		t.Fatal("tmpfs mounts or lifetime warning missing")
	}
	source, err := os.ReadFile("testdata/go/tmpfs-long.yaml")
	if err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	source = bytes.ReplaceAll(source, []byte("size: 1000000000"), []byte("size: 1000000000\n          mode: 0"))
	if err := os.WriteFile(invalid, source, 0600); err != nil {
		t.Fatal(err)
	}
	args[1] = invalid
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
			t.Fatalf("invalid option exit %d: %s", code, &stderr)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid tmpfs replaced output")
		}
	}
}
