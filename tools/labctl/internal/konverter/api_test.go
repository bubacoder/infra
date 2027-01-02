package konverter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAPIConversionAndCancellation(t *testing.T) {
	options := Options{ComposeFile: "testdata/go/minimal.yaml"}
	result, err := Convert(context.Background(), options)
	if err != nil || len(result.Manifest) == 0 {
		t.Fatalf("conversion: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err = Convert(ctx, options)
	if !errors.Is(err, context.Canceled) || len(result.Manifest) != 0 {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestAPIMissingProfileAndInjectedSectionConflict(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(compose, []byte("services:\n  app:\n    image: nginx\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("version: 1\nstackProfile:\n  file: missing.yaml\n  missing: error\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Convert(context.Background(), Options{ComposeFile: compose, ConfigFiles: []string{config}})
	if !errors.Is(err, ErrRequiredStackProfileMissing) {
		t.Fatalf("missing profile: %v", err)
	}
	if err := os.WriteFile(config, []byte("version: 1\nsecretEnvironment: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	options := Options{
		ComposeFile: compose,
		ConfigFiles: []string{config},
		SecretEnvironment: map[string]map[string]SecretReference{
			"app": {"TOKEN": {Name: "app-secret", Key: "TOKEN"}},
		},
	}
	_, err = Convert(context.Background(), options)
	if err == nil {
		t.Fatal("expected duplicate section error")
	}
	options.SecretEnvironment = map[string]map[string]SecretReference{}
	_, err = Convert(context.Background(), options)
	if err != nil {
		t.Fatalf("absent injected section: %v", err)
	}
}

func TestFIFOInputsRejected(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	fifo := filepath.Join(dir, "fifo")
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(compose, []byte("services:\n  app:\n    image: nginx\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, options := range []Options{
		{ComposeFile: fifo},
		{ComposeFile: compose, ConfigFiles: []string{fifo}},
	} {
		if _, err := Convert(context.Background(), options); err == nil {
			t.Fatal("FIFO accepted")
		}
	}
	if err := os.WriteFile(config, []byte("version: 1\nnfsInventory: fifo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(context.Background(), Options{ComposeFile: compose, ConfigFiles: []string{config}}); err == nil {
		t.Fatal("FIFO inventory accepted")
	}
	overlay := filepath.Join(dir, "overlay")
	if err := os.Mkdir(overlay, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(overlay, ".env"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(context.Background(), Options{ComposeFile: compose, EnvOverlayPath: overlay}); err == nil {
		t.Fatal("FIFO dotenv accepted")
	}
}
