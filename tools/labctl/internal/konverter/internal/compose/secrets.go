package compose

import (
	"fmt"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

func mapSecretDefinitions(model map[string]any, mappings map[string]projectinput.SecretReference, metadata *projectinput.Metadata) error {
	definitions, _ := model["secrets"].(map[string]any)
	for name := range mappings {
		if _, exists := definitions[name]; !exists {
			return fmt.Errorf("secret mapping %s does not match a declared Compose secret", name)
		}
	}
	for _, name := range sortedKeys(definitions) {
		ref, ok := mappings[name]
		if !ok {
			return fmt.Errorf("secret %s requires explicit --secret-map COMPOSE=SECRET/KEY; local secret files are never read", name)
		}
		if ref.Name == "" || ref.Key == "" {
			return fmt.Errorf("secret %s requires a non-empty Kubernetes Secret name and key", name)
		}
		// An explicit mapping replaces the source before interpolation/loading so
		// required file-path variables, environment sources and bytes stay untouched.
		definitions[name] = map[string]any{"external": true, "name": ref.Name}
		metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "external-secret", Path: "secrets." + name, Message: "explicit mapping references an existing Kubernetes Secret key; original secret source is not read or generated; existence is not checked"})
	}
	return nil
}
