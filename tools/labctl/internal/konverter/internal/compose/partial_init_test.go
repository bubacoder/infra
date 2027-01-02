package compose

import (
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

func TestPartialPreservesConventionalInitializerDependency(t *testing.T) {
	for _, depends := range []any{
		map[string]any{"worker-init": map[string]any{"condition": "service_completed_successfully"}},
		[]any{"worker-init"},
	} {
		worker := map[string]any{"depends_on": depends}
		root := map[string]any{"services": map[string]any{"worker": worker, "worker-init": map[string]any{}}}
		omitUnsupportedFields(root, &projectinput.Metadata{})
		if _, exists := worker["depends_on"]; !exists {
			t.Fatal("partial conversion removed conventional dependency")
		}
	}
}
