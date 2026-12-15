package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIEnvironmentOverlayFixture(t *testing.T) {
	root := t.TempDir()
	base, overlay := filepath.Join(root, "normal", "host"), filepath.Join(root, "target")
	for _, directory := range []string{base, overlay} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for source, target := range map[string]string{"compose.yaml": filepath.Join(root, "compose.yaml"), "normal.env": filepath.Join(root, "normal", ".env"), "kubernetes.env.worker": filepath.Join(overlay, ".env.worker")} {
		data, err := os.ReadFile(filepath.Join("testdata/go/environment-overlays", source))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	output := filepath.Join(root, "manifests.yaml")
	baseArgs := []string{"--compose", filepath.Join(root, "compose.yaml"), "--output", output, "--cluster-env-path", base}
	for _, mode := range []string{"normal", "overlay", "cli"} {
		args := append([]string{}, baseArgs...)
		if mode != "normal" {
			args = append(args, "--env-overlay-path", overlay)
		}
		if mode == "cli" {
			args = append(args, "--env", "APP_BACKEND_URL=http://explicit.example.invalid")
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), args, &stderr); code != 0 {
			t.Fatalf("%s exit %d: %s", mode, code, &stderr)
		}
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		want := "http://backend:8080"
		if mode == "overlay" {
			want = "http://backend.backend.svc:8080"
		}
		if mode == "cli" {
			want = "http://explicit.example.invalid"
		}
		if !bytes.Contains(data, []byte(want)) || bytes.Contains(data, []byte("UNREFERENCED")) || strings.Contains(stderr.String(), want) {
			t.Fatal("CLI overlay, injection boundary or safe diagnostics incorrect")
		}
	}
}

func TestCLIEnvironmentOverlayFailuresPreserveOutput(t *testing.T) {
	for _, kind := range []string{"empty-flag", "missing-value", "repeated-flag", "missing-dir", "not-directory", "empty-directory", "unrelated-only", "bad-dotenv", "bad-normal", "invalid-utf8", "file-is-directory", "unreadable", "required"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "unreadable" && os.Geteuid() == 0 {
				t.Skip("root can read mode-000 files")
			}
			root := t.TempDir()
			overlay, base := filepath.Join(root, "target"), filepath.Join(root, "normal")
			for _, dir := range []string{overlay, base} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(filename, value string) {
				t.Helper()
				if err := os.WriteFile(filename, []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			input, output := filepath.Join(root, "compose.yaml"), filepath.Join(root, "manifests.yaml")
			write(input, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    environment: {VALUE: '${VALUE:?required}'}\n")
			write(output, "original manifest\n")
			write(filepath.Join(base, ".env"), "VALUE=normal\n")
			write(filepath.Join(overlay, ".env"), "VALUE=overlay\n")
			args := []string{"--compose", input, "--output", output, "--cluster-env-path", base, "--env-overlay-path", overlay}
			want := 1
			switch kind {
			case "empty-flag":
				args[len(args)-1] = ""
				want = 2
			case "repeated-flag":
				args = append(args, "--env-overlay-path", overlay)
				want = 2
			case "missing-value":
				args = args[:len(args)-1]
				want = 2
			case "missing-dir":
				args[len(args)-1] = filepath.Join(root, "missing")
				want = 2
			case "not-directory":
				args[len(args)-1] = input
				want = 2
			case "empty-directory", "unrelated-only":
				if err := os.Remove(filepath.Join(overlay, ".env")); err != nil {
					t.Fatal(err)
				}
				if kind == "unrelated-only" {
					write(filepath.Join(overlay, ".env.other"), "VALUE=unrelated\n")
				}
			case "bad-dotenv":
				write(filepath.Join(overlay, ".env"), "BROKEN sensitive-marker\n")
			case "bad-normal":
				write(filepath.Join(base, ".env"), "BROKEN sensitive-marker\n")
			case "invalid-utf8":
				write(filepath.Join(overlay, ".env"), "VALUE=\xff\n")
			case "file-is-directory":
				if err := os.Remove(filepath.Join(overlay, ".env")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(overlay, ".env"), 0o700); err != nil {
					t.Fatal(err)
				}
				want = 2
			case "unreadable":
				if err := os.Chmod(filepath.Join(overlay, ".env"), 0); err != nil {
					t.Fatal(err)
				}
				want = 2
			case "required":
				write(filepath.Join(overlay, ".env"), "VALUE=\n")
			}
			var stderr bytes.Buffer
			if code := run(context.Background(), args, &stderr); code != want || strings.Contains(stderr.String(), "sensitive-marker") {
				t.Fatalf("wanted exit %d without values, got %d: %s", want, code, &stderr)
			}
			after, err := os.ReadFile(output)
			if err != nil || string(after) != "original manifest\n" {
				t.Fatal("failed overlay load changed existing output")
			}
		})
	}
}
