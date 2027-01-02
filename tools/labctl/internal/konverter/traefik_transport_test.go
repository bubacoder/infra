package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLITransportReferences(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output.yaml")
	args := []string{"--compose", "testdata/go/traefik-transports.yaml", "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("serversTransport:")) != 2 || !bytes.Contains(before, []byte("synthetic-file@file")) {
		t.Fatal("transport references missing")
	}
	source, err := os.ReadFile("testdata/go/traefik-transports.yaml")
	if err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	source = bytes.ReplaceAll(source, []byte("synthetic-file@file"), []byte("synthetic-file@docker"))
	if err := os.WriteFile(invalid, source, 0600); err != nil {
		t.Fatal(err)
	}
	args[1] = invalid
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
			t.Fatalf("invalid transport exit %d", code)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("failure replaced manifests")
		}
	}
}
