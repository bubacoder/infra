package compose

import (
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"go.yaml.in/yaml/v4"
)

func prepareDeviceDeclarations(content []byte, options devicepolicy.Options, metadata *projectinput.Metadata) ([]byte, error) {
	model, err := decodeSingle(content)
	if err != nil {
		return nil, err
	}
	services, _ := model["services"].(map[string]any)
	changed := false
	for _, name := range sortedKeys(services) {
		s, _ := services[name].(map[string]any)
		if _, exists := s["devices"]; !exists {
			continue
		}
		if options.Mode() == "reject" {
			return nil, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".devices", Message: "devices require explicit disabled or enabled device policy, including in partial conversion"}
		}
		if options.Mode() == "disabled" {
			if metadata.DeviceDeclarations == nil {
				metadata.DeviceDeclarations = map[string]bool{}
			}
			metadata.DeviceDeclarations[name] = true
			delete(s, "devices")
			changed = true
		}
	}
	if !changed {
		return content, nil
	}
	return yaml.Marshal(model)
}
