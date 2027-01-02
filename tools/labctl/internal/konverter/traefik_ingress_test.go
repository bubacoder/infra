package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLITraefikIngressTrust(t *testing.T) {
	output := filepath.Join(t.TempDir(), "manifest.yaml")
	args := []string{"--compose", "testdata/go/traefik-ingress-policy.yaml", "--output", output}
	var stderr bytes.Buffer
	trusted := []string{"--traefik-namespace", "synthetic-controller", "--traefik-pod-selector", "app.kubernetes.io/name=synthetic-traefik"}
	if code := run(context.Background(), append(args, trusted...), &stderr); code != 0 {
		t.Fatalf("valid grant failed: %d %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(before, []byte("name: traefik-web")) {
		t.Fatal("explicit policy missing")
	}
	for _, tc := range []struct {
		flags []string
		code  int
	}{
		{[]string{"--traefik-namespace", "controller"}, 1},
		{[]string{"--traefik-pod-selector", "app=traefik"}, 1},
		{append(append([]string{}, trusted...), "--network-policy=none"), 1},
		{[]string{"--traefik-namespace", "controller", "--traefik-pod-selector", "app="}, 2},
		{append(append([]string{}, trusted...), "--traefik-pod-selector", "app.kubernetes.io/name=other"), 2},
	} {
		if code := run(context.Background(), append(args, tc.flags...), &stderr); code != tc.code {
			t.Fatalf("wrong exit: %d wanted %d", code, tc.code)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid declaration replaced output")
		}
	}
}
