package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLILoadBalancerTrafficPolicy(t *testing.T) {
	dir := t.TempDir()
	config, output := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "output.yaml")
	base := []string{"--compose", "testdata/go/loadbalancer.yaml", "--config", config, "--output", output}
	for _, policy := range []string{"Local", "Cluster"} {
		content := "version: 1\nloadBalancer:\n  externalTrafficPolicy: " + policy + "\n"
		if err := os.WriteFile(config, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), base, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, &stderr)
		}
		body, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Count(body, []byte("externalTrafficPolicy: "+policy)) != 2 {
			t.Fatal("traffic policy missing or applied to internal Services")
		}
	}
	before, _ := os.ReadFile(output)
	for _, policy := range []string{"''", "local", "Wrong", "[Local]"} {
		if err := os.WriteFile(config, []byte("version: 1\nloadBalancer:\n  externalTrafficPolicy: "+policy+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
			var stderr bytes.Buffer
			if code := run(context.Background(), append(append([]string{}, base...), extra...), &stderr); code != 1 {
				t.Fatalf("invalid policy exit %d", code)
			}
			after, _ := os.ReadFile(output)
			if !bytes.Equal(before, after) {
				t.Fatal("failure replaced existing manifests")
			}
		}
	}
	if err := os.WriteFile(config, []byte("version: 1\nloadBalancer:\n  externalTrafficPolicy: Local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), append(append([]string{}, base...), "--publish-mode", "nodeport"), &stderr); code != 1 {
		t.Fatalf("incompatible publication mode exit %d: %s", code, &stderr)
	}
	after, _ := os.ReadFile(output)
	if !bytes.Equal(before, after) {
		t.Fatal("incompatible override replaced manifests")
	}
}
