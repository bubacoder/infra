package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLINetworkNoneAndAtomicFailure(t *testing.T) {
	fixture, err := os.ReadFile("testdata/go/network-none.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "compose.yaml"), filepath.Join(root, "manifests.yaml")
	for _, partial := range []bool{false, true} {
		if err := os.WriteFile(input, fixture, 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"--compose", input, "--output", output, "--init-service", "prepare"}
		if partial {
			args = append(args, "--allow-unsupported")
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), args, &stderr); code != 0 {
			t.Fatalf("none conversion failed: %d %s", code, &stderr)
		}
		before, err := os.ReadFile(output)
		if err != nil || !bytes.Contains(before, []byte("ingressDeny:")) || !bytes.Contains(before, []byte("egressDeny:")) || !bytes.Contains(stderr.Bytes(), []byte("unlike Docker none")) {
			t.Fatal("missing deny-all policy or approximation warning")
		}
		for _, invalid := range [][]byte{
			bytes.Replace(fixture, []byte("    network_mode: none\n"), nil, 1),
			bytes.ReplaceAll(fixture, []byte("network_mode: none"), []byte("network_mode: host")),
		} {
			if err := os.WriteFile(input, invalid, 0o600); err != nil {
				t.Fatal(err)
			}
			stderr.Reset()
			if code := run(context.Background(), args, &stderr); code != 1 {
				t.Fatalf("invalid mode must fail: %d %s", code, &stderr)
			}
			after, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed conversion changed existing output")
			}
		}
		if err := os.WriteFile(input, fixture, 0o600); err != nil {
			t.Fatal(err)
		}
		stderr.Reset()
		if code := run(context.Background(), append(args, "--network-policy", "none"), &stderr); code != 1 {
			t.Fatalf("policy-free mode must fail: %d %s", code, &stderr)
		}
	}
}
