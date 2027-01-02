package compose

import (
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"go.yaml.in/yaml/v4"
)

// Only these explicitly approved fields are discarded before interpolation and
// normalization. Other unsupported runtime/resource settings still fail closed.
func omitRuntimeFields(content []byte, metadata *projectinput.Metadata) ([]byte, error) {
	model, err := decodeSingle(content)
	if err != nil {
		return nil, err
	}
	services, _ := model["services"].(map[string]any)
	changed := false
	for _, name := range sortedKeys(services) {
		service, _ := services[name].(map[string]any)
		for _, field := range []string{"cpu_shares", "extra_hosts", "pids_limit", "ulimits"} {
			if _, exists := service[field]; exists {
				delete(service, field)
				warning := projectinput.ExtraHostsOmission(name)
				if field == "cpu_shares" {
					warning = projectinput.CPUSharesOmission(name)
				}
				if field == "ulimits" {
					warning = projectinput.UlimitsOmission(name)
				}
				if field == "pids_limit" {
					warning = projectinput.PidsLimitOmission(name)
				}
				metadata.Diagnostics = append(metadata.Diagnostics, warning)
				changed = true
			}
		}
	}
	if !changed {
		return content, nil
	}
	return yaml.Marshal(model)
}
