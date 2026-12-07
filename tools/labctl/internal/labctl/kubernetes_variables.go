package labctl

import (
	"errors"
	"path/filepath"
)

// ResolveKubernetesVariables reads only requested private inputs for a trusted
// configuration helper. It does not convert or contact the selected cluster.
func ResolveKubernetesVariables(filename, stack string, names []string) (map[string]string, error) {
	config, err := loadKubernetesManifest(filename)
	if err != nil {
		return nil, err
	}
	for _, entry := range config.Services {
		if selected, ok := entry[stack]; ok {
			env, secrets, err := mergeDockerSettings(
				dockerSettings{Environment: config.Defaults.Environment, Secrets: config.Defaults.Secrets},
				dockerSettings{Environment: selected.Settings.Environment, Secrets: selected.Settings.Secrets})
			if err != nil {
				return nil, err
			}
			helperSecrets := map[string]secretFileReference{}
			for _, source := range []map[string]secretFileReference{config.Defaults.HelperSecrets, selected.Settings.HelperSecrets} {
				for key, ref := range source {
					helperSecrets[key] = ref
				}
			}
			for key, ref := range helperSecrets {
				if _, exists := env[key]; exists {
					return nil, errors.New("helper secret conflicts with environment")
				}
				if _, exists := secrets[key]; exists {
					return nil, errors.New("helper secret conflicts with workload secret")
				}
				secrets[key] = ref
			}
			result := map[string]string{}
			base, err := filepath.EvalSymlinks(filepath.Dir(filename))
			if err != nil {
				return nil, errors.New("cannot resolve profile directory")
			}
			for _, name := range names {
				if !interpolationKey.MatchString(name) {
					return nil, errors.New("invalid requested variable")
				}
				if value, ok := env[name]; ok {
					result[name] = value
				} else if ref, ok := secrets[name]; ok && ref.ComposeSecret == "" {
					value, err := readSecretFile(ref.File, base)
					if err != nil {
						return nil, errors.New("invalid or unsafe secret input")
					}
					result[name] = string(value)
				} else {
					return nil, errors.New("requested variable is absent or file-mounted")
				}
			}
			return result, nil
		}
	}
	return nil, errors.New("stack is not registered")
}
