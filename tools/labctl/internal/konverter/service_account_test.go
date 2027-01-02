package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIServiceAccountTokens(t *testing.T) {
	output := filepath.Join(t.TempDir(), "manifest.yaml")
	for _, enabled := range []bool{false, true} {
		args := []string{"--compose", "testdata/go/minimal.yaml", "--output", output}
		want := "automountServiceAccountToken: false"
		if enabled {
			args = append(args, "--automount-service-account-token")
			want = "automountServiceAccountToken: true"
		}
		var stderr bytes.Buffer
		if code := run(context.Background(), args, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, &stderr)
		}
		data, err := os.ReadFile(output)
		if err != nil || !bytes.Contains(data, []byte(want)) {
			t.Fatalf("explicit token policy missing: %v", err)
		}
	}
}

func TestCLIServiceAccountConflictPreservesOutput(t *testing.T) {
	output := filepath.Join(t.TempDir(), "manifest.yaml")
	args := []string{"--compose", "testdata/go/service-account.yaml", "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("disabled tokens must allow read-only mount: %d %s", code, &stderr)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--automount-service-account-token"}, {"--automount-service-account-token", "--allow-unsupported"}} {
		if code := run(context.Background(), append(args, extra...), &stderr); code != 1 {
			t.Fatalf("token opt-in conflict must fail: %d %s", code, &stderr)
		}
		after, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("conflict replaced output")
		}
	}
}
