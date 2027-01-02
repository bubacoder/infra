package compose

import (
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"strings"
)

// Reject obsolete public Konverter labels before normalization or partial
// conversion can hide them. Internal labels are projected only after this gate.
func rejectLegacyKonverterLabels(value any, service string) error {
	check := func(key string) error {
		key = strings.ToLower(key)
		if strings.HasPrefix(key, "konverter.") {
			return diagnostic.Diagnostic{Code: "invalid-connection", Path: "services." + service + ".labels", Message: "Konverter labels are no longer supported; use x-kubernetes"}
		}
		return nil
	}
	switch labels := value.(type) {
	case map[string]any:
		for _, key := range sortedKeys(labels) {
			if err := check(key); err != nil {
				return err
			}
		}
	case []any:
		for _, entry := range labels {
			if text, ok := entry.(string); ok {
				key, _, _ := strings.Cut(text, "=")
				if err := check(key); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
