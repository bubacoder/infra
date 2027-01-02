package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIStorageConfig(t *testing.T) {
	dir := t.TempDir()
	source := "testdata/go/storage-claims.yaml"
	config := filepath.Join(dir, "config.yaml")
	output := filepath.Join(dir, "output.yaml")
	for _, tc := range []struct {
		name, storage string
		code          int
		claims        bool
	}{
		{"enabled", "storage: {createClaims: true, defaultSize: 16Gi, storageClass: local-path}\n", 0, true},
		{"disabled", "", 0, false},
		{"missing size", "storage: {createClaims: true, storageClass: local-path}\n", 1, false},
		{"bad size", "storage: {createClaims: true, defaultSize: -1Gi, storageClass: local-path}\n", 1, false},
		{"missing class", "storage: {createClaims: true, defaultSize: 16Gi}\n", 1, false},
		{"disabled settings", "storage: {defaultSize: 16Gi}\n", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte("version: 1\n"+tc.storage), 0600); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(output)
			var stderr bytes.Buffer
			code := run(context.Background(), []string{"--compose", source, "--config", config, "--output", output}, &stderr)
			if code != tc.code {
				t.Fatalf("exit %d want %d: %s", code, tc.code, &stderr)
			}
			after, _ := os.ReadFile(output)
			if code != 0 {
				if !bytes.Equal(before, after) {
					t.Fatal("failure replaced output")
				}
				return
			}
			count := bytes.Count(after, []byte("kind: PersistentVolumeClaim"))
			if tc.claims && (count != 1 || !bytes.Contains(after, []byte("storage: 16Gi")) || !bytes.Contains(after, []byte("storageClassName: local-path"))) {
				t.Fatalf("wrong claims: %s", after)
			}
			if tc.claims && bytes.Count(after, []byte("claimName: application-data")) != 2 {
				t.Fatal("shared claim override not preserved")
			}
			if !tc.claims && count != 0 {
				t.Fatal("unexpected claim generation")
			}
		})
	}
}

func TestStorageClassDefaultAndClaimSizes(t *testing.T) {
	dir := t.TempDir()
	common := filepath.Join(dir, "common.yaml")
	stack := filepath.Join(dir, "stack.yaml")
	output := filepath.Join(dir, "output.yaml")
	if err := os.WriteFile(common, []byte("version: 1\nstorageDefaults: {storageClass: local-path}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stack, []byte("version: 1\nstorage:\n  createClaims: true\n  claimSizes: {application-data: 7Gi}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--config", stack, "--output", output}, &stderr); code != 0 {
		t.Fatalf("conversion failed: %s", &stderr)
	}
	data, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(data, []byte("storage: 7Gi")) || !bytes.Contains(data, []byte("storageClassName: local-path")) {
		t.Fatalf("claim size or class missing: %s (%v)", data, err)
	}
	stderr.Reset()
	if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--output", output}, &stderr); code != 0 {
		t.Fatalf("defaults without opt-in failed: %s", &stderr)
	}
	data, _ = os.ReadFile(output)
	if bytes.Contains(data, []byte("kind: PersistentVolumeClaim")) {
		t.Fatal("shared defaults must not enable claim creation")
	}
}

func TestSharedStorageSizeDefault(t *testing.T) {
	dir := t.TempDir()
	common := filepath.Join(dir, "common.yaml")
	stack := filepath.Join(dir, "stack.yaml")
	output := filepath.Join(dir, "output.yaml")
	if err := os.WriteFile(common, []byte("version: 1\nstorageDefaults: {storageClass: local-path, defaultSize: 10Gi}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stack, []byte("version: 1\nstorage: {createClaims: true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--config", stack, "--output", output}, &stderr); code != 0 {
		t.Fatalf("conversion failed: %s", &stderr)
	}
	data, _ := os.ReadFile(output)
	if !bytes.Contains(data, []byte("storage: 10Gi")) {
		t.Fatal("shared size was not applied")
	}
	if err := os.WriteFile(stack, []byte("version: 1\nstorage: {createClaims: true, defaultSize: 3Gi, claimSizes: {application-data: 2Gi}}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--config", stack, "--output", output}, &stderr); code != 0 {
		t.Fatalf("override conversion failed: %s", &stderr)
	}
	data, _ = os.ReadFile(output)
	if !bytes.Contains(data, []byte("storage: 2Gi")) {
		t.Fatal("per-claim override was not applied")
	}
	if err := os.WriteFile(common, []byte("version: 1\nstorageDefaults: {storageClass: local-path, defaultSize: -1Gi}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--output", output}, &stderr); code == 0 {
		t.Fatal("invalid shared size accepted")
	}
}

func TestSharedClaimCreationDefaultAndExplicitOptOut(t *testing.T) {
	dir := t.TempDir()
	common := filepath.Join(dir, "common.yaml")
	stack := filepath.Join(dir, "stack.yaml")
	output := filepath.Join(dir, "output.yaml")
	if err := os.WriteFile(common, []byte("version: 1\nstorageDefaults: {createClaims: true, storageClass: local-path, defaultSize: 10Gi}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, storage string
		wantClaim     bool
	}{
		{"inherited", "", true},
		{"explicit opt-out", "storage: {createClaims: false}\n", false},
		{"explicit opt-in", "storage: {createClaims: true}\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(stack, []byte("version: 1\n"+tc.storage), 0600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			if code := run(context.Background(), []string{"--compose", "testdata/go/storage-claims.yaml", "--config", common, "--config", stack, "--output", output}, &stderr); code != 0 {
				t.Fatalf("conversion failed: %s", &stderr)
			}
			data, _ := os.ReadFile(output)
			if bytes.Contains(data, []byte("kind: PersistentVolumeClaim")) != tc.wantClaim {
				t.Fatal("unexpected claim creation behavior")
			}
		})
	}
}
