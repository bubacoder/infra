package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLINFSInventory(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	compose := "testdata/go/nfs.yaml"
	config := write("config.yaml", "version: 1\nnamespace: sample-k3s\nnfsInventory: inventory.yaml\n")
	inventory := write("inventory.yaml", "version: 1\nserver: 192.0.2.10\nclients: [192.0.2.20]\ndataRoots: [/srv/media]\nbackingMounts: [/srv]\nexports:\n  files:\n    source: /srv/media/files\n    serverPath: /srv/files\n    access: read-only\n    capacity: 1Gi\n")
	out := filepath.Join(dir, "out.yaml")
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", compose, "--config", config, "--output", out}, &stderr); code != 0 {
		t.Fatalf("conversion failed: %s", &stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil || !bytes.Contains(data, []byte("kind: PersistentVolume\n")) || !bytes.Contains(data, []byte("kind: PersistentVolumeClaim\n")) || !bytes.Contains(data, []byte("readOnly: true")) || !bytes.Contains(data, []byte("namespace: sample-k3s")) {
		t.Fatalf("missing NFS output: %v", err)
	}
	before, _ := os.ReadFile(inventory)
	stderr.Reset()
	if code := run(context.Background(), []string{"--compose", compose, "--config", config, "--output", inventory}, &stderr); code != 1 {
		t.Fatalf("inventory overwrite accepted: %d %s", code, &stderr)
	}
	after, _ := os.ReadFile(inventory)
	if !bytes.Equal(before, after) {
		t.Fatal("inventory overwritten")
	}
	write("config.yaml", "version: 1\nnfsInventory: ''\n")
	stderr.Reset()
	if code := run(context.Background(), []string{"--compose", compose, "--config", config, "--output", out}, &stderr); code != 1 {
		t.Fatalf("empty inventory path accepted: %d %s", code, &stderr)
	}
}

func TestCLINFSWithClaimOwnershipAndOverrides(t *testing.T) {
	dir := t.TempDir()
	inventory := "version: 1\nserver: 192.0.2.10\nclients: [192.0.2.20]\ndataRoots: [/srv/media]\nbackingMounts: [/srv]\nexports:\n  files:\n    source: /srv/media\n    serverPath: /srv/media\n    access: read-only\n    capacity: 1Gi\n"
	config := `version: 1
namespace: storage-example
nfsInventory: inventory.yaml
networkPolicy: none
storage:
  createClaims: true
  defaultSize: 5Gi
  storageClass: local-path
  bindClaims:
    /srv/app/data: worker-data
  ownershipInits:
    - service: worker
      source: /srv/app/data
      image: busybox:1.36@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662
      uid: 1000
      gid: 1000
workloadOverrides:
  worker:
    omitReadOnlyMounts: [/optional]
    omitPublishedPorts: true
    routerMiddlewares:
      worker: reviewed-auth@file
`
	for name, content := range map[string]string{"inventory.yaml": inventory, "config.yaml": config} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "out.yaml")
	var stderr bytes.Buffer
	code := run(context.Background(), []string{"--compose", "testdata/go/storage-profile.yaml", "--config", filepath.Join(dir, "config.yaml"), "--recreate-service", "worker", "--output", out}, &stderr)
	if code != 0 {
		t.Fatalf("conversion failed: %s", &stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"kind: PersistentVolume\n", "claimName: worker-data", "initialize-volume-ownership", "reviewed-auth@file", "type: Recreate", "readOnly: true"} {
		if !bytes.Contains(data, []byte(expected)) {
			t.Fatalf("missing output %q", expected)
		}
	}
	for _, unwanted := range []string{"/optional", "original-auth@file", "type: LoadBalancer", "5353"} {
		if bytes.Contains(data, []byte(unwanted)) {
			t.Fatalf("unexpected output %q", unwanted)
		}
	}
}
