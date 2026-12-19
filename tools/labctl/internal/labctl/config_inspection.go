package labctl

import (
	"errors"
	"path/filepath"
	"strings"
)

// inspectionEntry contains resolved non-secret settings and file references,
// never credential contents. Do not serialize it.
type inspectionEntry struct {
	stack, state string
	environment  map[string]string
	secrets      map[string]secretFileReference
	kubernetes   KubernetesOptions
}

func inspectionEntries(filename, backend, selected string, target KubernetesOptions) ([]inspectionEntry, error) {
	if selected != "" {
		if _, _, err := splitStack(selected); err != nil {
			return nil, err
		}
	}
	filename, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	var entries []inspectionEntry
	if backend == "compose" {
		config, err := loadServicesConfig(filename)
		if err != nil {
			return nil, err
		}
		if err := validateDockerStates(config); err != nil {
			return nil, err
		}
		for _, item := range config.Services {
			for stack, service := range item {
				if selected != "" && stack != selected {
					continue
				}
				env, secrets, err := mergeDockerSettings(config.Defaults, service.Settings)
				if err != nil {
					return nil, err
				}
				env, err = expandDockerEnvironment(env, secrets)
				if err != nil {
					return nil, err
				}
				entries = append(entries, inspectionEntry{stack: stack, state: configuredState(service.State), environment: env, secrets: secrets})
			}
		}
	} else if backend == "kubernetes" {
		if conversionInputsSpecified(target) {
			return nil, errors.New("conversion settings belong in the services file")
		}
		config, err := loadKubernetesManifest(filename)
		if err != nil {
			return nil, err
		}
		target, err = resolveConfiguredTarget(filename, config.Kubernetes, target)
		if err != nil {
			return nil, err
		}
		for _, item := range config.Services {
			for stack, service := range item {
				if selected != "" && stack != selected {
					continue
				}
				secrets := map[string]secretFileReference{}
				for _, source := range []map[string]secretFileReference{config.Defaults.Secrets, service.Settings.Secrets} {
					for key, ref := range source {
						secrets[key] = ref
					}
				}
				options := resolveKubernetesSettings(filepath.Dir(filename), config.Defaults, service.Settings, target)
				if err := expandKubernetesEnvironment(&options, config.Defaults, service.Settings); err != nil {
					return nil, err
				}
				entries = append(entries, inspectionEntry{
					stack: stack, state: configuredState(service.State), secrets: secrets,
					kubernetes: options,
				})
			}
		}
	} else {
		return nil, errors.New("unknown services backend")
	}
	if selected != "" && len(entries) == 0 {
		return nil, errors.New("stack is not registered in selected services configuration")
	}
	return entries, nil
}

func configuredState(state string) string {
	if state == "" {
		return "up"
	}
	return strings.ToLower(state)
}
