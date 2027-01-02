package konverter

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceProfileCLI(t *testing.T) {
	dir := replacementFixture(t)
	profile := filepath.Join(dir, "kubernetes.yaml")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(profile, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("version: 1\nresources:\n  dashboard:\n    requests:\n      cpu: 100m\n      memory: 512Mi\n    limits:\n      memory: 2Gi\n")
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatalf("%d: %s", code, log)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"100m", "512Mi", "2Gi"} {
		if !strings.Contains(string(before), want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, invalid := range []string{
		"version: 1\nresources:\n  absent:\n    limits:\n      memory: 2Gi\n",
		"version: 1\nresources:\n  dashboard:\n    limits:\n      memory: nope\n",
		"version: 1\nresources:\n  dashboard:\n    limits:\n      gpu: 1\n",
	} {
		write(invalid)
		if code, _ := runReplacement(t, dir, output); code == 0 {
			t.Fatal("expected failure")
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("failed conversion modified output")
		}
	}
}
