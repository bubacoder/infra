package conversion

import (
	"encoding/json"
	"maps"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
)

func omitUnsupportedProject(project *types.Project, preserveDependencies ...bool) (*types.Project, []diagnostic.Diagnostic) {
	copy := *project
	copy.Services = maps.Clone(project.Services)
	var diagnostics []diagnostic.Diagnostic
	for _, name := range project.ServiceNames() {
		service := copy.Services[name]
		encoded, _ := json.Marshal(service)
		var fields map[string]any
		_ = json.Unmarshal(encoded, &fields)
		for _, field := range []string{"build", "depends_on", "deploy", "env_file"} {
			if field == "depends_on" && len(preserveDependencies) > 0 && preserveDependencies[0] {
				continue
			}
			if _, exists := fields[field]; exists {
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + name + "." + field, Message: "explicit --allow-unsupported: field omitted, not translated"})
			}
		}
		service.Build = nil
		if len(preserveDependencies) == 0 || !preserveDependencies[0] {
			service.DependsOn = nil
		}
		service.Deploy = nil
		service.EnvFiles = nil
		service.Networks = maps.Clone(service.Networks)
		for _, network := range sortedStrings(service.Networks) {
			original := service.Networks[network]
			if original == nil {
				continue
			}
			settings := *original
			if len(settings.Aliases) > 0 || settings.Ipv4Address != "" || settings.Ipv6Address != "" || settings.Priority != 0 {
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + name + ".networks." + network, Message: "explicit --allow-unsupported: Docker aliases/static addressing/priority omitted"})
			}
			settings.Aliases = nil
			settings.Ipv4Address = ""
			settings.Ipv6Address = ""
			settings.Priority = 0
			service.Networks[network] = &settings
		}
		copy.Services[name] = service
	}
	return &copy, diagnostics
}
