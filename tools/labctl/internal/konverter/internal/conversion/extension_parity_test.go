package conversion

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
)

func TestExtensionConnectionAndRollout(t *testing.T) {
	header := "name: parity\nservices:\n  worker:\n    image: example.invalid/worker:1\n"
	cases := []string{
		header + `    x-kubernetes:
      rollout:
        strategy: recreate
      connections:
        db:
          service: database/postgresql
          ports: "5432/tcp"
`,
	}
	for _, content := range cases {
		filename := filepath.Join(t.TempDir(), "compose.yaml")
		if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: filename, NetworkPolicy: "cilium"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := ConvertWithOptions(bundle.Project, Options{NetworkPolicy: "cilium", Input: &bundle.Metadata})
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := manifest.Encode(result.Objects)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(encoded), "type: Recreate") || !strings.Contains(string(encoded), "namespace: database") {
			t.Fatal("extension did not generate the selected rollout and connection")
		}
	}
}
