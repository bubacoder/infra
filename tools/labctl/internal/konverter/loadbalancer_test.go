package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLILoadBalancer(t *testing.T) {
	dir := t.TempDir()
	output, config := filepath.Join(dir, "output.yaml"), filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte("version: 1\npublishMode: loadbalancer\n"), 0600); err != nil {
		t.Fatal(err)
	}
	defaultConfig := filepath.Join(dir, "defaults.yaml")
	if err := os.WriteFile(defaultConfig, []byte("version: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base := []string{"--compose", "testdata/go/loadbalancer.yaml", "--output", output}
	for _, extra := range [][]string{nil, {"--publish-mode", "loadbalancer"}, {"--config", config}, {"--config", defaultConfig}} {
		var stderr bytes.Buffer
		if code := run(context.Background(), append(append([]string{}, base...), extra...), &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, &stderr)
		}
		body, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(body, []byte("type: LoadBalancer")) != 2 || bytes.Count(body, []byte("type: ClusterIP")) != 2 || !bytes.Contains(body, []byte("kind: IngressRoute")) || bytes.Contains(body, []byte("nodePort:")) {
			t.Fatal("missing independent publications/routes/internal ports")
		}
		if !bytes.Contains(stderr.Bytes(), []byte("bypass Traefik")) {
			t.Fatal("direct publication security warning missing")
		}
	}
	before, _ := os.ReadFile(output)
	source, err := os.ReadFile(base[1])
	if err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(invalid, bytes.ReplaceAll(source, []byte("9001:9001"), []byte("1883:9001")), 0600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
		args := []string{"--compose", invalid, "--output", output, "--publish-mode", "loadbalancer"}
		var stderr bytes.Buffer
		if code := run(context.Background(), append(args, extra...), &stderr); code != 1 {
			t.Fatalf("duplicate publication exit %d: %s", code, &stderr)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid mapping replaced existing output")
		}
	}
	for _, tc := range []struct {
		extra []string
		code  int
	}{
		{[]string{"--publish-mode", "wrong"}, 2},
		{[]string{"--publish-mode="}, 2},
		{[]string{"--config", config, "--publish-mode", "nodeport"}, 1},
	} {
		var stderr bytes.Buffer
		if code := run(context.Background(), append(append([]string{}, base...), tc.extra...), &stderr); code != tc.code {
			t.Fatalf("exit %d, want %d: %s", code, tc.code, &stderr)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("failure changed existing output")
		}
	}
	for _, mode := range []string{"wrong", "''"} {
		if err := os.WriteFile(config, []byte("version: 1\npublishMode: "+mode+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), append(append([]string{}, base...), "--config", config), &stderr); code != 1 {
			t.Fatalf("invalid config exit %d", code)
		}
		after, _ := os.ReadFile(output)
		if !bytes.Equal(before, after) {
			t.Fatal("invalid config replaced existing output")
		}
	}
	if err := os.WriteFile(config, []byte("version: 1\npublishMode: nodeport\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), append(append([]string{}, base...), "--config", config), &stderr); code != 1 {
		t.Fatalf("config must select NodePort validation: %s", &stderr)
	}
	if code := run(context.Background(), append(append([]string{}, base...), "--config", config, "--publish-mode", "loadbalancer"), &stderr); code != 0 {
		t.Fatalf("CLI must override config: %s", &stderr)
	}
}
