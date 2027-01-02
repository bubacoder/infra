package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIUnconfinedProfilesAndFailurePreservation(t *testing.T) {
	fixture, err := os.ReadFile("testdata/go/unconfined-profiles.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input, output := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "manifests.yaml")
	if err := os.WriteFile(input, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--compose", input, "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	if !strings.Contains(stderr.String(), "seccomp Unconfined") || !strings.Contains(stderr.String(), "AppArmor Unconfined") {
		t.Fatal("missing security warnings")
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(before, []byte("appArmorProfile:")) != 2 || bytes.Count(before, []byte("seccompProfile:")) != 2 || bytes.Count(before, []byte("type: Unconfined")) != 4 {
		t.Fatal("serialized profiles missing or leaked into control container")
	}
	for _, partial := range []bool{false, true} {
		for _, replacement := range []string{"seccomp=synthetic-profile-withheld", "seccomp:unconfined, seccomp=unconfined"} {
			invalid := bytes.Replace(fixture, []byte("seccomp:unconfined"), []byte(replacement), 1)
			if err := os.WriteFile(input, invalid, 0o600); err != nil {
				t.Fatal(err)
			}
			argv := append([]string{}, args...)
			if partial {
				argv = append(argv, "--allow-unsupported")
			}
			stderr.Reset()
			if code := run(context.Background(), argv, &stderr); code != 1 || strings.Contains(stderr.String(), "synthetic-profile-withheld") {
				t.Fatalf("expected safe configuration error: %d %s", code, &stderr)
			}
			after, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("invalid profiles changed existing manifests")
			}
		}
	}
}
