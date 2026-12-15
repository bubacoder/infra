package compose

import (
	"bytes"
	"fmt"
	"io"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"go.yaml.in/yaml/v4"
)

func decodeSingle(content []byte) (map[string]any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("only a single Compose document is supported")
	}
	return root, nil
}

// Only explicitly enumerated fields are eligible for partial conversion.
// Never relax security validation,
// unknown Traefik settings, invalid Kubernetes resources, or mount options.
func omitUnsupportedFields(root map[string]any, metadata *projectinput.Metadata, preserveDependencies ...bool) {
	services, _ := root["services"].(map[string]any)
	// Preserve dependency edges for conventionally selected initializers even
	// in partial mode; the converter must validate rather than drop them.
	conventional := false
	for name, value := range services {
		service, _ := value.(map[string]any)
		init := name + "-init"
		if _, exists := services[init]; !exists {
			continue
		}
		switch dependencies := service["depends_on"].(type) {
		case map[string]any:
			_, conventional = dependencies[init]
		case []any:
			for _, dependency := range dependencies {
				if dependency == init {
					conventional = true
				}
			}
		}
		if conventional {
			break
		}
	}
	for _, name := range sortedKeys(services) {
		service, _ := services[name].(map[string]any)
		for _, field := range []string{"build", "depends_on", "deploy", "env_file"} {
			if field == "depends_on" && (conventional || len(preserveDependencies) > 0 && preserveDependencies[0]) {
				continue
			}
			if _, exists := service[field]; exists {
				delete(service, field)
				metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + name + "." + field, Message: "explicit --allow-unsupported: this field is omitted; runtime behavior is not preserved"})
			}
		}
		networks, _ := service["networks"].(map[string]any)
		for _, network := range sortedKeys(networks) {
			settings, _ := networks[network].(map[string]any)
			for _, field := range []string{"aliases", "ipv4_address", "ipv6_address", "priority"} {
				if _, exists := settings[field]; exists {
					delete(settings, field)
					metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + name + ".networks." + network + "." + field, Message: "explicit --allow-unsupported: Docker DNS aliases/static addressing/priority are not translated"})
				}
			}
		}
	}
}
