package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIDockerNetworkLabel(t *testing.T) {
	fixture, err := os.ReadFile("testdata/go/traefik-docker-network.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input, output := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "manifests.yaml")
	if err := os.WriteFile(input, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--compose", input, "--output", output, "--traefik-namespace", "synthetic-controller", "--traefik-pod-selector", "app=synthetic-traefik"}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("Docker-provider backend network selector omitted")) {
		t.Fatal("missing omission diagnostic")
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(before, []byte("name: traefik-editor")) || !bytes.Contains(before, []byte("reviewed-auth@file")) {
		t.Fatal("explicit controller grant or middleware missing")
	}
	for _, replacement := range []string{"traefik.docker.network.other: proxy", "TRAEFIK.DOCKER.NETWORK: proxy\n      traefik.docker.network: proxy"} {
		invalid := bytes.Replace(fixture, []byte("traefik.docker.network: proxy"), []byte(replacement), 1)
		if err := os.WriteFile(input, invalid, 0o600); err != nil {
			t.Fatal(err)
		}
		stderr.Reset()
		if code := run(context.Background(), args, &stderr); code != 1 {
			t.Fatalf("wanted invalid configuration: %d %s", code, &stderr)
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("invalid label replaced existing manifests")
		}
	}
}
