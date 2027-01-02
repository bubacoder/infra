package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomepageDiscoveryConfig(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.yaml")
	args := []string{"--compose", "testdata/go/homepage-discovery/compose.yaml", "--config", "testdata/go/homepage-discovery/common.yaml", "--output", out}
	var log bytes.Buffer
	if code := run(context.Background(), args, &log); code != 0 {
		t.Fatalf("%d: %s", code, &log)
	}
	data, _ := os.ReadFile(out)
	for _, value := range []string{"gethomepage.dev/enabled:", "gethomepage.dev/pod-selector:", "gethomepage.dev/name: Web test"} {
		if !strings.Contains(string(data), value) {
			t.Fatalf("missing %s", value)
		}
	}
	if _, err := loadCLIConfigs([]string{"testdata/go/homepage-discovery/common.yaml", "testdata/go/homepage-discovery/common.yaml"}); err == nil {
		t.Fatal("duplicate common setting accepted")
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "false.yaml")
	os.WriteFile(config, []byte("version: 1\nhomepageDiscovery: false\n"), 0600)
	args[3] = config
	log.Reset()
	if code := run(context.Background(), args, &log); code != 0 {
		t.Fatal(&log)
	}
	data, _ = os.ReadFile(out)
	if strings.Contains(string(data), "gethomepage.dev/") {
		t.Fatal("discovery enabled with false")
	}
	invalid := []byte("version: 1\nhomepageDiscovery: not-a-boolean\n")
	if _, err := parseCLIConfig(invalid); err == nil {
		t.Fatal("invalid discovery setting accepted")
	}
}
