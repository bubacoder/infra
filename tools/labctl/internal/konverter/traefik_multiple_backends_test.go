package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIMultipleTraefikBackends(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "output.yaml")
	args := []string{"--compose", "testdata/go/traefik-multiple-backends.yaml", "--output", output, "--traefik-namespace", "synthetic-controller", "--traefik-pod-selector", "app=synthetic-traefik"}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("kind: IngressRoute")) != 3 || !bytes.Contains(before, []byte("name: http-8081")) {
		t.Fatal("multi-backend output missing")
	}
	source, err := os.ReadFile("testdata/go/traefik-multiple-backends.yaml")
	if err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "ambiguous.yaml")
	source = bytes.ReplaceAll(source, []byte("      traefik.http.routers.desktop.service: desktop\n"), nil)
	if err := os.WriteFile(invalid, source, 0600); err != nil {
		t.Fatal(err)
	}
	args[1] = invalid
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
			t.Fatalf("invalid selection exit %d: %s", code, &stderr)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("failure replaced existing manifests")
		}
	}
}
