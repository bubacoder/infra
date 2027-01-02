package compose

import (
	"fmt"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// Remove selected Compose values before interpolation, so their variables are
// never resolved or included in the normalized project.
func stripSecretEnvironment(services map[string]any, refs map[string]map[string]projectinput.SecretReference) error {
	for name, variables := range refs {
		svc, ok := services[name].(map[string]any)
		if !ok || len(variables) == 0 {
			return fmt.Errorf("secretEnvironment: unknown service or empty mapping")
		}
		found := map[string]int{}
		switch env := svc["environment"].(type) {
		case map[string]any:
			for key := range variables {
				if _, ok := env[key]; ok {
					delete(env, key)
					found[key]++
				}
			}
		case []any:
			filtered := make([]any, 0, len(env))
			for _, entry := range env {
				value, ok := entry.(string)
				if !ok {
					return fmt.Errorf("secretEnvironment: invalid environment entry")
				}
				key, _, _ := strings.Cut(value, "=")
				if _, selected := variables[key]; selected {
					found[key]++
				} else {
					filtered = append(filtered, entry)
				}
			}
			svc["environment"] = filtered
		default:
			return fmt.Errorf("secretEnvironment: service must declare environment")
		}
		for key := range variables {
			if found[key] != 1 {
				return fmt.Errorf("secretEnvironment: selected environment variable must occur exactly once")
			}
		}
	}
	return nil
}
