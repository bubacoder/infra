package compose

import (
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

func TestStripSecretEnvironment(t *testing.T) {
	ref := map[string]map[string]projectinput.SecretReference{
		"app": {"SECRET": {Name: "app-secret", Key: "value"}},
	}
	for _, tc := range []struct {
		name string
		env  any
		fail bool
	}{
		{"mapping", map[string]any{"SECRET": "${MISSING:?fail}", "OTHER": "ok"}, false},
		{"list", []any{"SECRET=${MISSING:?fail}", "OTHER=ok"}, false},
		{"duplicate", []any{"SECRET=one", "SECRET=two"}, true},
		{"missing", map[string]any{"OTHER": "ok"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			services := map[string]any{"app": map[string]any{"environment": tc.env}}
			err := stripSecretEnvironment(services, ref)
			if (err != nil) != tc.fail {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
