package labctl

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

func (s dockerSettings) validate() error {
	for key, value := range s.Environment {
		if !interpolationKey.MatchString(key) || strings.ContainsRune(value, 0) {
			return errors.New("invalid Docker interpolation environment")
		}
	}
	for key, ref := range s.Secrets {
		if !interpolationKey.MatchString(key) || !ref.valid() {
			return errors.New("invalid Docker secret file reference")
		}
		if ref.ComposeSecret != "" && !validSecretName(ref.ComposeSecret) {
			return errors.New("invalid Compose secret name")
		}
		if _, exists := s.Environment[key]; exists {
			return fmt.Errorf("Docker variable %s cannot be both environment and secret in the same scope", key)
		}
	}
	return nil
}

// CompareDockerVariableFile compares without returning either credential.
func CompareDockerVariableFile(filename, stack, name, reference string) (bool, error) {
	values, err := ResolveDockerVariables(filename, stack, []string{name})
	if err != nil {
		return false, err
	}
	base, err := filepath.EvalSymlinks(filepath.Dir(filename))
	if err != nil {
		return false, errors.New("cannot resolve Docker configuration directory")
	}
	value, err := readSecretFile(reference, base)
	if err != nil {
		return false, errors.New("invalid or unsafe comparison secret file")
	}
	return subtle.ConstantTimeCompare([]byte(values[name]), value) == 1, nil
}

func mergeDockerSettings(defaults, stack dockerSettings) (map[string]string, map[string]secretFileReference, error) {
	env := map[string]string{}
	secrets := map[string]secretFileReference{}
	for _, settings := range []dockerSettings{defaults, stack} {
		for key, value := range settings.Environment {
			delete(secrets, key)
			env[key] = value
		}
		for key, value := range settings.Secrets {
			if _, exists := settings.Environment[key]; exists {
				return nil, nil, fmt.Errorf("Docker variable %s cannot be both environment and secret in the same scope", key)
			}
			delete(env, key)
			secrets[key] = value
		}
	}
	return env, secrets, nil
}

func resolveDockerSettings(dir string, defaults, stack dockerSettings) (map[string]string, error) {
	env, secrets, err := mergeDockerSettings(defaults, stack)
	if err != nil {
		return nil, err
	}
	env, err = expandDockerEnvironment(env, secrets)
	if err != nil {
		return nil, err
	}
	for key, ref := range secrets {
		// Resolve only the manifest's directory symlink, such as localhost ->
		// the selected host. The secret reader rejects symlinks in the file path.
		base, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, errors.New("cannot resolve Docker configuration directory")
		}
		value, err := readSecretFile(ref.source(), base)
		if err != nil {
			return nil, errors.New("invalid or unsafe Docker secret file")
		}
		if ref.ComposeSecret != "" {
			path := ref.source()
			if path == "~" || strings.HasPrefix(path, "~/") {
				return nil, errors.New("Compose file secret requires an absolute or profile-relative path")
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(base, path)
			}
			env[key] = path
		} else {
			env[key] = string(value)
		}
	}
	return env, nil
}

// ResolveDockerVariables resolves only explicitly requested values for a
// declared stack. Unrequested secret files are never opened.
func ResolveDockerVariables(filename, stack string, names []string) (map[string]string, error) {
	if filename == "" || stack == "" || len(names) == 0 {
		return nil, errors.New("config, stack and at least one variable are required")
	}
	config, err := loadServicesConfig(filename)
	if err != nil {
		return nil, err
	}
	var selected dockerSettings
	found := false
	for _, entry := range config.Services {
		if service, ok := entry[stack]; ok {
			selected, found = service.Settings, true
			break
		}
	}
	if !found {
		return nil, errors.New("stack is not declared in Docker configuration")
	}
	return resolveSelectedDockerVariables(filename, config.Defaults, selected, names)
}

// ResolveDockerDefaults resolves selected shared variables without stack overrides.
func ResolveDockerDefaults(filename string, names []string) (map[string]string, error) {
	if filename == "" || len(names) == 0 {
		return nil, errors.New("config and at least one variable are required")
	}
	config, err := loadServicesConfig(filename)
	if err != nil {
		return nil, err
	}
	return resolveSelectedDockerVariables(filename, config.Defaults, dockerSettings{}, names)
}

// DockerEnvironment returns only manifest environment values, never secret files.
// An empty stack selects defaults; an empty names list selects all environment values.
func DockerEnvironment(filename, stack string, names []string) (map[string]string, error) {
	if filename == "" {
		return nil, errors.New("config is required")
	}
	config, err := loadServicesConfig(filename)
	if err != nil {
		return nil, err
	}
	var selected dockerSettings
	if stack != "" {
		found := false
		for _, entry := range config.Services {
			if service, ok := entry[stack]; ok {
				selected, found = service.Settings, true
				break
			}
		}
		if !found {
			return nil, errors.New("stack is not declared in Docker configuration")
		}
	}
	env, secrets, err := mergeDockerSettings(config.Defaults, selected)
	if err != nil {
		return nil, err
	}
	env, err = expandDockerEnvironment(env, secrets)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return env, nil
	}
	result := make(map[string]string, len(names))
	for _, name := range names {
		if !interpolationKey.MatchString(name) {
			return nil, errors.New("invalid requested Docker variable")
		}
		value, ok := env[name]
		if !ok {
			return nil, fmt.Errorf("requested Docker environment variable %s is not declared", name)
		}
		result[name] = value
	}
	return result, nil
}

func resolveSelectedDockerVariables(filename string, defaults, selected dockerSettings, names []string) (map[string]string, error) {
	env, secrets, err := mergeDockerSettings(defaults, selected)
	if err != nil {
		return nil, err
	}
	env, err = expandDockerEnvironment(env, secrets)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(names))
	for _, name := range names {
		if !interpolationKey.MatchString(name) {
			return nil, errors.New("invalid requested Docker variable")
		}
		if value, ok := env[name]; ok {
			result[name] = value
		} else if ref, ok := secrets[name]; ok {
			base, err := filepath.EvalSymlinks(filepath.Dir(filename))
			if err != nil {
				return nil, errors.New("cannot resolve Docker configuration directory")
			}
			value, err := readSecretFile(ref.source(), base)
			if err != nil {
				return nil, errors.New("invalid or unsafe Docker secret file")
			}
			if ref.ComposeSecret != "" {
				if ref.source() == "~" || strings.HasPrefix(ref.source(), "~/") {
					return nil, errors.New("Compose file secret requires an absolute or profile-relative path")
				}
				path := ref.source()
				if !filepath.IsAbs(path) {
					path = filepath.Join(base, path)
				}
				result[name] = path
			} else {
				result[name] = string(value)
			}
		} else {
			return nil, fmt.Errorf("requested Docker variable %s is not declared", name)
		}
	}
	return result, nil
}

// Expand manifest-to-manifest references only after defaults and per-stack
// settings have merged. Secret values, inherited shell variables and legacy
// dotenv inputs are deliberately not sources for expansion.
func expandDockerEnvironment(values map[string]string, secrets map[string]secretFileReference) (map[string]string, error) {
	return expandManifestEnvironment(values, secrets, "Docker", false)
}

func expandManifestEnvironment(values map[string]string, secrets map[string]secretFileReference, backend string, secretFirst bool) (map[string]string, error) {
	resolved := make(map[string]string, len(values))
	visiting := map[string]bool{}
	var expand func(string) (string, error)
	expand = func(key string) (string, error) {
		if value, ok := resolved[key]; ok {
			return value, nil
		}
		if visiting[key] {
			return "", fmt.Errorf("circular %s environment reference involving %s", backend, key)
		}
		raw, exists := values[key]
		if !exists {
			if _, secret := secrets[key]; secret {
				return "", fmt.Errorf("%s environment must not reference secret %s", backend, key)
			}
			return "", fmt.Errorf("%s environment reference %s is not declared", backend, key)
		}
		visiting[key] = true
		var result strings.Builder
		for {
			start := strings.Index(raw, "${")
			if start < 0 {
				result.WriteString(raw)
				break
			}
			result.WriteString(raw[:start])
			raw = raw[start+2:]
			end := strings.IndexByte(raw, '}')
			if end < 0 || !interpolationKey.MatchString(raw[:end]) {
				return "", fmt.Errorf("invalid %s environment reference in %s; use ${NAME}", backend, key)
			}
			if _, secret := secrets[raw[:end]]; secret && secretFirst {
				return "", fmt.Errorf("%s environment must not reference secret %s", backend, raw[:end])
			}
			dependency, err := expand(raw[:end])
			if err != nil {
				return "", err
			}
			result.WriteString(dependency)
			raw = raw[end+1:]
			if result.Len() > maxSecretFileBytes {
				return "", fmt.Errorf("expanded %s environment value %s is too large", backend, key)
			}
		}
		if result.Len() > maxSecretFileBytes {
			return "", fmt.Errorf("expanded %s environment value %s is too large", backend, key)
		}
		delete(visiting, key)
		resolved[key] = result.String()
		return resolved[key], nil
	}
	for key := range values {
		if _, err := expand(key); err != nil {
			return nil, err
		}
	}
	return resolved, nil
}

func dockerSecretValues(env map[string]string, defaults, stack dockerSettings) []string {
	names := map[string]bool{}
	for _, settings := range []dockerSettings{defaults, stack} {
		for name := range settings.Environment {
			delete(names, name)
		}
		for name := range settings.Secrets {
			names[name] = true
		}
	}
	values := make([]string, 0, len(names))
	for name := range names {
		values = append(values, env[name])
	}
	return values
}
