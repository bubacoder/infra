package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLILoadBalancerAllowedCIDR(t *testing.T) {
	dir := t.TempDir()
	config, output := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "output.yaml")
	args := []string{"--compose", "testdata/go/loadbalancer.yaml", "--config", config, "--output", output}
	valid := "version: 1\nnetworkPolicy: cilium\nloadBalancer:\n  allowedCIDR: 192.0.2.0/24\n"
	if err := os.WriteFile(config, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("kind: CiliumNetworkPolicy")) != 2 || bytes.Count(before, []byte("192.0.2.0/24")) != 2 || !bytes.Contains(before, []byte("fromCIDR:")) {
		t.Fatal("CIDR grants missing")
	}
	for _, content := range []string{
		"version: 1\nloadBalancer:\n  allowedCIDR: ''\n",
		"version: 1\nloadBalancer:\n  allowedCIDR: invalid\n",
		"version: 1\nloadBalancer:\n  allowedCIDR: 192.0.2.7/24\n",
		"version: 1\nloadBalancer:\n  allowedCIDR: [192.0.2.0/24]\n",
		"version: 1\nloadBalancer:\n  typo: 192.0.2.0/24\n",
	} {
		if err := os.WriteFile(config, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		for _, extra := range [][]string{nil, {"--allow-unsupported"}} {
			if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
				t.Fatalf("invalid config exit %d", code)
			}
			after, _ := os.ReadFile(output)
			if !bytes.Equal(before, after) {
				t.Fatal("invalid config replaced manifests")
			}
		}
	}
	if err := os.WriteFile(config, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--network-policy", "none"}, {"--publish-mode", "nodeport"}} {
		if code := run(context.Background(), append(append([]string{}, args...), extra...), &stderr); code != 1 {
			t.Fatalf("incompatible override exit %d", code)
		}
	}
}
