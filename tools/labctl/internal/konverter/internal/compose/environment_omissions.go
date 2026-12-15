package compose

import (
	"fmt"
	"sort"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// Omit selected entries before interpolation, using the same occurrence checks
// as Secret-backed environment entries without introducing Secret references.
func omitEnvironment(services map[string]any, selected map[string][]string, metadata *projectinput.Metadata) error {
	omissions := map[string]map[string]projectinput.SecretReference{}
	for service, names := range selected {
		if len(names) == 0 {
			return fmt.Errorf("omitEnvironment requires nonempty variable lists")
		}
		omissions[service] = map[string]projectinput.SecretReference{}
		for _, name := range names {
			if name == "" {
				return fmt.Errorf("omitEnvironment requires nonempty variable names")
			}
			if _, exists := omissions[service][name]; exists {
				return fmt.Errorf("omitEnvironment requires unique variable names")
			}
			omissions[service][name] = projectinput.SecretReference{}
		}
	}
	if err := stripSecretEnvironment(services, omissions); err != nil {
		return fmt.Errorf("omitEnvironment: %w", err)
	}
	omittedServices := make([]string, 0, len(omissions))
	for service := range omissions {
		omittedServices = append(omittedServices, service)
	}
	sort.Strings(omittedServices)
	for _, service := range omittedServices {
		metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{
			Code: "explicit-omission", Path: "services." + service + ".environment",
			Message: "selected environment variables are omitted from Kubernetes before interpolation",
		})
	}
	return nil
}
