package labctl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type servicesConfig struct {
	Backend  string                     `yaml:"backend"`
	Version  int                        `yaml:"version"`
	Defaults dockerSettings             `yaml:"defaults"`
	Services []map[string]serviceConfig `yaml:"services"`
}

type serviceConfig struct {
	State    string         `yaml:"state"`
	Note     string         `yaml:"note"`
	Settings dockerSettings `yaml:",inline"`
}

type dockerSettings struct {
	Environment map[string]string              `yaml:"environment"`
	Secrets     map[string]secretFileReference `yaml:"secrets"`
}

func decodeServicesYAML(content []byte, output any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(output); err != nil {
		return errors.New("invalid services YAML: unknown, duplicate or malformed fields; use ordered category/name: entries (config migrate converts the old format)")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("services configuration requires one YAML document")
	}
	return nil
}

func validateStackEntries[T any](entries []map[string]T) error {
	seen := map[string]bool{}
	for _, entry := range entries {
		if len(entry) != 1 {
			return errors.New("each services entry must contain exactly one category/name key")
		}
		for stack := range entry {
			if strings.Contains(stack, "\\") || strings.ContainsFunc(stack, unicode.IsControl) {
				return errors.New("invalid stack identifier")
			}
			if _, _, err := splitStack(stack); err != nil {
				return err
			}
			if seen[stack] {
				return fmt.Errorf("duplicate stack %s", stack)
			}
			seen[stack] = true
		}
	}
	return nil
}

func loadServicesConfig(filename string) (servicesConfig, error) {
	content, err := os.ReadFile(filename)
	if err != nil {
		return servicesConfig{}, fmt.Errorf("load services configuration %s: %w", filename, err)
	}
	var config servicesConfig
	if err := decodeServicesYAML(content, &config); err != nil {
		return servicesConfig{}, err
	}
	if err := validateConfigBackend(config.Backend, "compose"); err != nil {
		return servicesConfig{}, err
	}
	if err := validateStackEntries(config.Services); err != nil {
		return servicesConfig{}, err
	}
	if config.Version != 0 && config.Version != 1 {
		return servicesConfig{}, errors.New("Docker services configuration supports version: 1")
	}
	if err := config.Defaults.validate(); err != nil {
		return servicesConfig{}, err
	}
	for _, entry := range config.Services {
		for _, service := range entry {
			if err := service.Settings.validate(); err != nil {
				return servicesConfig{}, err
			}
		}
	}
	if config.Services == nil {
		return servicesConfig{}, errors.New("invalid configuration: services key not found")
	}
	return config, nil
}

// ValidateDockerConfig checks only manifest structure and does not read Secret
// files, run Docker or change host state.
func ValidateDockerConfig(filename string) error {
	if filename == "" {
		return errors.New("config validate requires explicit --config")
	}
	config, err := loadServicesConfig(filename)
	if err != nil {
		return err
	}
	return validateDockerConfig(config)
}

func validateDockerConfig(config servicesConfig) error {
	if err := validateDockerStates(config); err != nil {
		return err
	}
	for _, entry := range config.Services {
		for stack, service := range entry {
			env, secrets, err := mergeDockerSettings(config.Defaults, service.Settings)
			if err != nil {
				return fmt.Errorf("%s: %w", stack, err)
			}
			if _, err := expandDockerEnvironment(env, secrets); err != nil {
				return fmt.Errorf("%s: %w", stack, err)
			}
		}
	}
	return nil
}

func validateDockerStates(config servicesConfig) error {
	for _, entry := range config.Services {
		for _, service := range entry {
			if service.State != "" && !ValidOperation(strings.ToLower(service.State)) {
				return errors.New("invalid Docker service state")
			}
		}
	}
	return nil
}
