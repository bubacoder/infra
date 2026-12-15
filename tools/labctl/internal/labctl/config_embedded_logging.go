package labctl

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// MigrateEmbeddedLogging compares each selected external policy with its
// service-local Compose equivalent before switching the private profile.
// It never prints policy contents, touches secrets, or deletes the old inputs.
func MigrateEmbeddedLogging(filename, stacksRoot string, stacks []string) (string, error) {
	if len(stacks) == 0 {
		return "", errors.New("select at least one stack")
	}
	selected := map[string]bool{}
	for _, stack := range stacks {
		if selected[stack] {
			return "", errors.New("duplicate selected stack")
		}
		selected[stack] = true
	}
	return migrateServicesConfig(filename, func(data []byte) ([]byte, bool, error) {
		normalized, _, err := flattenServicesYAMLForMigration(data, true)
		if err != nil {
			return nil, false, err
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(normalized, &doc); err != nil || len(doc.Content) != 1 {
			return nil, false, errors.New("invalid services document")
		}
		root := doc.Content[0]
		var services *yaml.Node
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "services" {
				services = root.Content[i+1]
			}
			if root.Content[i].Value == "defaults" {
				defaults := root.Content[i+1]
				for j := 0; j+1 < len(defaults.Content); j += 2 {
					if defaults.Content[j].Value == "applicationLogging" {
						return nil, false, errors.New("migration requires a profile without a default external logging policy")
					}
				}
			}
		}
		if services == nil || services.Kind != yaml.SequenceNode {
			return nil, false, errors.New("invalid services sequence")
		}
		found := map[string]bool{}
		for _, entry := range services.Content {
			if entry.Kind != yaml.MappingNode || len(entry.Content) != 2 || !selected[entry.Content[0].Value] {
				continue
			}
			stack, settings := entry.Content[0].Value, entry.Content[1]
			if settings.Kind != yaml.MappingNode {
				return nil, false, errors.New("selected stack has no explicit settings")
			}
			var external string
			var field *yaml.Node
			for i := 0; i+1 < len(settings.Content); i += 2 {
				switch settings.Content[i].Value {
				case "applicationLogging":
					field = settings.Content[i]
					external = settings.Content[i+1].Value
				case "embeddedApplicationLogging":
					return nil, false, errors.New("selected stack already has an embedded logging setting")
				}
			}
			if external == "" || field == nil {
				return nil, false, errors.New("selected stack has no explicit external logging policy")
			}
			var referenced func(*yaml.Node, *yaml.Node) bool
			referenced = func(node, target *yaml.Node) bool {
				if node.Kind == yaml.AliasNode && node.Alias == target {
					return true
				}
				for _, child := range node.Content {
					if referenced(child, target) {
						return true
					}
				}
				return false
			}
			for i := 0; i+1 < len(settings.Content); i += 2 {
				if settings.Content[i] == field && referenced(&doc, settings.Content[i+1]) {
					return nil, false, errors.New("logging policy value is aliased; migrate it explicitly before retrying")
				}
			}
			if external == "~" || strings.HasPrefix(external, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil, false, errors.New("cannot resolve logging input")
				}
				external = filepath.Join(home, strings.TrimPrefix(external, "~/"))
			} else if !filepath.IsAbs(external) {
				external = filepath.Join(filepath.Dir(filename), external)
			}
			category, name, err := splitStack(stack)
			if err != nil {
				return nil, false, errors.New("invalid selected stack")
			}
			policyData, err := os.ReadFile(external)
			if err != nil {
				return nil, false, errors.New("cannot read selected external logging policy")
			}
			if len(policyData) > 1024*1024 {
				return nil, false, errors.New("external logging policy exceeds size limit")
			}
			composeData, err := os.ReadFile(filepath.Join(stacksRoot, category, name, name+".yaml"))
			if err != nil {
				return nil, false, errors.New("cannot read selected Compose stack")
			}
			var policy struct {
				Version  int            `yaml:"version"`
				Services map[string]any `yaml:"services"`
			}
			var project struct {
				Services map[string]struct {
					Extension struct {
						Logging any `yaml:"applicationLogging"`
					} `yaml:"x-kubernetes"`
				} `yaml:"services"`
			}
			decoder := yaml.NewDecoder(bytes.NewReader(policyData))
			decoder.KnownFields(true)
			if decoder.Decode(&policy) != nil || policy.Version != 1 || len(policy.Services) == 0 || yaml.Unmarshal(composeData, &project) != nil {
				return nil, false, errors.New("invalid logging policy or Compose stack")
			}
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				return nil, false, errors.New("logging policy must contain one document")
			}
			for name, service := range project.Services {
				embedded := service.Extension.Logging
				existing, ok := policy.Services[name]
				if fields, valid := embedded.(map[string]any); valid {
					if _, old := fields["console"]; old {
						return nil, false, errors.New("console adapters are unsupported; use a config file replacement before migrating")
					}
				}
				if (embedded != nil || ok) && (!ok || !reflect.DeepEqual(existing, embedded)) {
					return nil, false, errors.New("embedded logging does not match the selected external policy")
				}
			}
			for name := range policy.Services {
				if _, ok := project.Services[name]; !ok {
					return nil, false, errors.New("external logging references an unknown service")
				}
			}
			for i := 0; i+1 < len(settings.Content); i += 2 {
				if settings.Content[i] == field {
					settings.Content = append(settings.Content[:i], settings.Content[i+2:]...)
					break
				}
			}
			found[stack] = true
		}
		if len(found) != len(selected) {
			return nil, false, errors.New("selected stack not found")
		}
		var out bytes.Buffer
		encoder := yaml.NewEncoder(&out)
		encoder.SetIndent(2)
		if encoder.Encode(&doc) != nil || encoder.Close() != nil {
			return nil, false, errors.New("cannot encode migrated profile")
		}
		if _, err := parseKubernetesManifest(out.Bytes()); err != nil {
			return nil, false, errors.New("migrated Kubernetes profile is invalid or contains unmigrated policies")
		}
		return out.Bytes(), true, nil
	})
}
