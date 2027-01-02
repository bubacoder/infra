package compose

import (
	"context"
	"strings"
	"testing"
)

func TestNetworkNoneLoading(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, declaration := range []string{"none", "'${SYNTHETIC_MODE}'"} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    network_mode: "+declaration+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium", Environment: map[string]string{"SYNTHETIC_MODE": "none"}, AllowUnsupported: partial})
			if err != nil {
				t.Fatal(err)
			}
			if bundle.Project.Services["worker"].NetworkMode != "none" || len(bundle.Project.Services["worker"].Networks) != 0 {
				t.Fatal("none must survive normalization without default network membership")
			}
		}
		for _, mode := range []string{"none", "reject", ""} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    network_mode: none\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: mode, AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "network_mode") {
				t.Fatalf("none requires Cilium: %v", err)
			}
		}
		for _, mode := range []string{"host", "bridge", "service:worker", "container:worker"} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    network_mode: '${SYNTHETIC_MODE}'\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium", Environment: map[string]string{"SYNTHETIC_MODE": mode}, AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "network_mode") {
				t.Fatalf("unsupported modes must fail after interpolation: %v", err)
			}
		}
	}
}
