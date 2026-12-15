package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIConnectionLabels(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output.yaml")
	args := []string{"--compose", "testdata/go/connect-client.yaml", "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(before, []byte("namespace: connect-database")) {
		t.Fatal("external policy missing")
	}
	for _, flags := range [][]string{{"--network-policy=none"}, {"--network-policy=reject"}, {"--network-policy=none", "--allow-unsupported"}} {
		if code := run(context.Background(), append(append([]string{}, args...), flags...), &stderr); code != 1 {
			t.Fatalf("unsupported mode exit %d", code)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid conversion replaced output")
		}
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	source, err := os.ReadFile("testdata/go/connect-client.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source = bytes.ReplaceAll(source, []byte("ports:"), []byte("typo:"))
	if err := os.WriteFile(invalid, source, 0600); err != nil {
		t.Fatal(err)
	}
	args[1] = invalid
	if code := run(context.Background(), append(args, "--allow-unsupported"), &stderr); code != 1 {
		t.Fatalf("unknown extension field exit %d", code)
	}
	after, _ := os.ReadFile(output)
	if !bytes.Equal(before, after) {
		t.Fatal("unknown extension field replaced output")
	}
}
