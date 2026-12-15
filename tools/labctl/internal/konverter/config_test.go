package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIConfig(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")
	output := filepath.Join(dir, "output.yaml")
	valid := "version: 1\nnetworkPolicy: cilium\ntraefik:\n  namespace: synthetic-controller\n  podSelector:\n    app: synthetic-traefik\n"
	args := []string{"--compose", "testdata/go/traefik-ingress-policy.yaml", "--output", output, "--config", config}
	for _, tc := range []struct {
		name, content string
		extra         []string
		code          int
	}{
		{"valid", valid, nil, 0},
		{"overrides", valid, []string{"--traefik-namespace", "other-controller", "--traefik-pod-selector", "component=other"}, 0},
		{"unknown", valid + "typo: true\n", nil, 1},
		{"nested unknown", valid + "  typo: true\n", nil, 1},
		{"version", "version: 2\n", nil, 1},
		{"missing version", "networkPolicy: cilium\n", nil, 1},
		{"multiple documents", valid + "---\nversion: 1\n", nil, 1},
		{"duplicate", valid + "networkPolicy: none\n", nil, 1},
		{"incompatible", valid, []string{"--network-policy", "none"}, 1},
		{"invalid policy", "version: 1\nnetworkPolicy: wrong\n", nil, 1},
		{"invalid selector", "version: 1\ntraefik:\n  namespace: controller\n  podSelector:\n    app: ''\n", nil, 1},
		{"missing selector", "version: 1\ntraefik:\n  namespace: controller\n", nil, 1},
		{"no trust", "version: 1\n", nil, 0},
		{"empty config flag", valid, []string{"--config="}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(output)
			var stderr bytes.Buffer
			code := run(context.Background(), append(append([]string{}, args...), tc.extra...), &stderr)
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, &stderr)
			}
			after, _ := os.ReadFile(output)
			if code != 0 && !bytes.Equal(before, after) {
				t.Fatal("failure replaced output")
			}
			if tc.name == "valid" && !bytes.Contains(after, []byte("k8s:app: synthetic-traefik")) {
				t.Fatal("config selector missing")
			}
			if tc.name == "overrides" && (!bytes.Contains(after, []byte("k8s:component: other")) || bytes.Contains(after, []byte("k8s:app: synthetic-traefik"))) {
				t.Fatal("CLI selectors must replace config selectors")
			}
		})
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 2 {
		t.Fatalf("missing config exit %d", code)
	}
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if code := run(context.Background(), args, &stderr); code != 2 {
		t.Fatalf("directory config exit %d", code)
	}
}

func TestLayeredConfig(t *testing.T) {
	dir := t.TempDir()
	common := filepath.Join(dir, "common.yaml")
	app := filepath.Join(dir, "app.yaml")
	out := filepath.Join(dir, "output.yaml")
	for path, content := range map[string]string{
		common: "version: 1\nnetworkPolicy: none\n",
		app:    "version: 1\nnamespace: sample-app\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--compose", "testdata/go/minimal.yaml", "--config", common, "--config", app, "--output", out}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("layered config: exit %d: %s", code, &stderr)
	}
	before, _ := os.ReadFile(out)
	if !bytes.Contains(before, []byte("name: sample-app")) {
		t.Fatal("app namespace missing")
	}
	if err := os.WriteFile(app, []byte("version: 1\nnetworkPolicy: cilium\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(context.Background(), args, &stderr); code != 1 {
		t.Fatalf("overlap exit %d: %s", code, &stderr)
	}
	after, _ := os.ReadFile(out)
	if !bytes.Equal(before, after) {
		t.Fatal("overlap replaced output")
	}
}

func TestLayeredInventoryOriginAndInputProtection(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	common := filepath.Join(shared, "common.yaml")
	app := filepath.Join(dir, "app.yaml")
	inventory := filepath.Join(shared, "inventory.yaml")
	for path, content := range map[string]string{
		common:    "version: 1\nnfsInventory: inventory.yaml\n",
		app:       "version: 1\nnamespace: sample-app\n",
		inventory: "version: 1\nserver: 192.0.2.10\nclients: [192.0.2.20]\ndataRoots: [/srv/media]\nbackingMounts: [/srv]\nexports:\n  media:\n    source: /srv/media\n    serverPath: /srv/media\n    access: read-only\n    capacity: 1Gi\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"--compose", "testdata/go/storage-profile.yaml", "--config", common, "--config", app}
	var stderr bytes.Buffer
	if code := run(context.Background(), append(base, "--output", filepath.Join(dir, "out.yaml")), &stderr); code != 0 {
		t.Fatalf("inventory origin: exit %d: %s", code, &stderr)
	}
	for _, input := range []string{common, app, inventory} {
		before, _ := os.ReadFile(input)
		stderr.Reset()
		if code := run(context.Background(), append(base, "--output", input), &stderr); code != 1 {
			t.Fatalf("input protection exit %d: %s", code, &stderr)
		}
		after, _ := os.ReadFile(input)
		if !bytes.Equal(before, after) {
			t.Fatal("configuration input overwritten")
		}
	}
}
