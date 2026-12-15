package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIDeviceProfileAndGlobalPolicy(t *testing.T) {
	root := t.TempDir()
	output := filepath.Join(root, "manifests.yaml")
	args := []string{"--compose", "testdata/go/device-profile.yaml", "--config", "testdata/go/device-profile-config.yaml", "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("explicit profile conversion failed: %d %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil || bytes.Count(before, []byte("example.com/amd-render-shared: \"1\"")) != 2 || !bytes.Contains(stderr.Bytes(), []byte("device")) {
		t.Fatalf("expected matching request/limit and explicit diagnostic: %s %v", before, err)
	}
	for _, partial := range []bool{false, true} {
		trial := append([]string{}, args...)
		trial = append(trial, "--device-policy", "reject")
		if partial {
			trial = append(trial, "--allow-unsupported")
		}
		stderr.Reset()
		if code := run(context.Background(), trial, &stderr); code != 1 {
			t.Fatalf("reject must override config and partial conversion: %d %s", code, &stderr)
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("failed device conversion changed existing output")
		}
	}
	stderr.Reset()
	if code := run(context.Background(), append(args, "--device-policy", "disabled"), &stderr); code != 0 {
		t.Fatalf("explicit CPU-only override failed: %d %s", code, &stderr)
	}
	disabled, err := os.ReadFile(output)
	if err != nil || bytes.Contains(disabled, []byte("example.com/amd-render-shared")) || !bytes.Contains(stderr.Bytes(), []byte("devices omitted")) {
		t.Fatal("disabled mode needs an omission warning and no device resource")
	}
}

func TestCLIInvalidDeviceProfilesPreserveOutput(t *testing.T) {
	fixture, err := os.ReadFile("testdata/go/device-profile.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "compose.yaml"), filepath.Join(root, "manifests.yaml")
	for _, partial := range []bool{false, true} {
		for _, policy := range []string{"enabled", "disabled"} {
			for _, invalid := range [][]byte{
				bytes.Replace(fixture, []byte("deviceProfile: amd-render-shared"), []byte("deviceProfile: unknown"), 1),
				bytes.Replace(fixture, []byte("deviceProfile: amd-render-shared"), []byte("deviceProfile: 'withheld malformed'"), 1),
			} {
				if err := os.WriteFile(input, invalid, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(output, []byte("existing-manifests\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args := []string{"--compose", input, "--output", output, "--config", "testdata/go/device-profile-config.yaml", "--device-policy", policy}
				if partial {
					args = append(args, "--allow-unsupported")
				}
				var stderr bytes.Buffer
				if code := run(context.Background(), args, &stderr); code != 1 || bytes.Contains(stderr.Bytes(), []byte("withheld")) {
					t.Fatalf("invalid profile must fail without leaking values: %d %s", code, &stderr)
				}
				after, err := os.ReadFile(output)
				if err != nil || string(after) != "existing-manifests\n" {
					t.Fatal("invalid profile replaced existing manifests")
				}
			}
		}
	}
}

func TestCLIDeviceConfigurationValidation(t *testing.T) {
	config, err := os.ReadFile("testdata/go/device-profile-config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	filename, output := filepath.Join(root, "config.yaml"), filepath.Join(root, "manifests.yaml")
	for _, invalid := range [][]byte{
		bytes.Replace(config, []byte("quantity: 1"), []byte("quantity: 0"), 1),
		bytes.Replace(config, []byte("quantity: 1"), []byte("quantity: 0.5"), 1),
		bytes.Replace(config, []byte("quantity: 1"), []byte("quantity: 1.5"), 1),
		bytes.Replace(config, []byte("name: example.com/amd-render-shared"), []byte("name: cpu"), 1),
		bytes.Replace(config, []byte("sharing: shared"), []byte("sharing: auto"), 1),
		bytes.Replace(config, []byte("quantity: 1"), []byte("quantity: 1\n        unknownField: true"), 1),
	} {
		if err := os.WriteFile(filename, invalid, 0o600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), []string{"--compose", "testdata/go/device-profile.yaml", "--config", filename, "--output", output}, &stderr); code != 1 {
			t.Fatalf("invalid device config accepted: %d %s", code, &stderr)
		}
		if _, err := os.Stat(output); !os.IsNotExist(err) {
			t.Fatal("invalid config must not create output")
		}
	}
	if err := os.WriteFile(filename, bytes.Replace(config, []byte("policy: enabled"), []byte("policy: disabled"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/device-profile.yaml", "--config", filename, "--device-policy", "enabled", "--output", output}, &stderr); code != 0 {
		t.Fatalf("explicit enabled override must beat disabled config: %d %s", code, &stderr)
	}
	result, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(result, []byte("example.com/amd-render-shared")) {
		t.Fatal("enabled override lost profile allocation")
	}
}
