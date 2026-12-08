package labctl

import (
	"errors"
	"sort"
)

// SecretDeclaration identifies a declared secret without exposing its contents.
type SecretDeclaration struct {
	Scope  string
	Name   string
	Kind   string
	source string
}

// SecretDeclarations loads declared secret references without opening credentials.
func SecretDeclarations(filename, backend string) ([]SecretDeclaration, error) {
	var result []SecretDeclaration
	add := func(scope, kind string, refs map[string]secretFileReference) {
		for name, ref := range refs {
			refKind := kind
			if ref.ComposeSecret != "" {
				refKind = "mount"
			}
			result = append(result, SecretDeclaration{Scope: scope, Name: name, Kind: refKind, source: ref.source()})
		}
	}
	if backend == "kubernetes" {
		config, err := loadKubernetesManifest(filename)
		if err != nil {
			return nil, err
		}
		add("defaults", "environment", config.Defaults.Secrets)
		add("defaults", "helper", config.Defaults.HelperSecrets)
		for _, entry := range config.Services {
			for stack, service := range entry {
				add(stack, "environment", service.Settings.Secrets)
				add(stack, "helper", service.Settings.HelperSecrets)
			}
		}
	} else if backend == "compose" {
		config, err := loadServicesConfig(filename)
		if err != nil {
			return nil, err
		}
		add("defaults", "environment", config.Defaults.Secrets)
		for _, entry := range config.Services {
			for stack, service := range entry {
				add(stack, "environment", service.Settings.Secrets)
			}
		}
	} else {
		return nil, errors.New("unsupported services backend")
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Scope != result[j].Scope {
			return result[i].Scope < result[j].Scope
		}
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].Kind < result[j].Kind
	})
	return result, nil
}
