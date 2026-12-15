package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIHostNetworkAcknowledgementAndAtomicFailure(t *testing.T) {
	fixture, err := os.ReadFile("testdata/go/network-host.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "compose.yaml"), filepath.Join(root, "manifests.yaml")
	for _, partial := range []bool{false, true} {
		if err := os.WriteFile(input, fixture, 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"--compose", input, "--output", output}
		if partial {
			args = append(args, "--allow-unsupported")
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), args, &stderr); code != 0 {
			t.Fatalf("acknowledged host mode failed: %d %s", code, &stderr)
		}
		before, err := os.ReadFile(output)
		if err != nil || !bytes.Contains(before, []byte("hostNetwork: true")) || !bytes.Contains(before, []byte("dnsPolicy: ClusterFirstWithHostNet")) || !bytes.Contains(stderr.Bytes(), []byte("explicitly acknowledged host networking")) {
			t.Fatal("missing host settings or security warning")
		}
		for _, invalid := range [][]byte{
			bytes.Replace(fixture, []byte("    x-kubernetes:\n      hostNetwork: true\n"), nil, 1),
			bytes.Replace(fixture, []byte("    network_mode: host\n"), nil, 1),
			bytes.Replace(fixture, []byte("    network_mode: host\n"), []byte("    network_mode: host\n    ports: ['8080:8080']\n"), 1),
			bytes.Replace(fixture, []byte("hostNetwork: true"), []byte("hostNetwork: false"), 1),
		} {
			if err := os.WriteFile(input, invalid, 0o600); err != nil {
				t.Fatal(err)
			}
			stderr.Reset()
			if code := run(context.Background(), args, &stderr); code != 1 {
				t.Fatalf("invalid host contract must fail: %d %s", code, &stderr)
			}
			after, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed host conversion replaced existing manifests")
			}
		}
	}
}
