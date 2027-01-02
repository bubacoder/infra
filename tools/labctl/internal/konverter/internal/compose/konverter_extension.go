package compose

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"go.yaml.in/yaml/v4"
)

// konverterExtension is the service-local, versioned-by-schema conversion input.
// The internal label projection is temporary: existing conversion validators
// consume the canonical representation after the public label gate.
type konverterExtension struct {
	Connections map[string]struct {
		Service string `yaml:"service"`
		Ports   string `yaml:"ports"`
	} `yaml:"connections"`
	Rollout *struct {
		Strategy        string `yaml:"strategy"`
		MaxSurge        string `yaml:"maxSurge"`
		MaxUnavailable  string `yaml:"maxUnavailable"`
		MinReadySeconds string `yaml:"minReadySeconds"`
	} `yaml:"rollout"`
	HostNetwork        *bool                          `yaml:"hostNetwork"`
	DisableTraefik     *bool                          `yaml:"disableTraefik"`
	DisableHomepage    *bool                          `yaml:"disableHomepageDiscovery"`
	DeviceProfile      string                         `yaml:"deviceProfile"`
	ApplicationLogging *applicationLogService         `yaml:"applicationLogging"`
	LoggingPolicy      *string                        `yaml:"loggingPolicy"`
	ConfigFiles        []ConfigFileReplacement        `yaml:"configFiles"`
	OmitEnvironment    []string                       `yaml:"omitEnvironment"`
	Access             map[string]any                 `yaml:"access"`
	Resources          map[string]any                 `yaml:"resources"`
	Workload           *projectinput.WorkloadOverride `yaml:"workload"`
}

func decodeKubernetesExtension(service map[string]any, name string) (*konverterExtension, error) {
	if _, exists := service["x-konverter"]; exists {
		return nil, fmt.Errorf("service %s: x-konverter has been renamed to x-kubernetes", name)
	}
	raw, exists := service["x-kubernetes"]
	if !exists {
		return nil, nil
	}
	data, err := yaml.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("service %s: invalid x-kubernetes", name)
	}
	var extension konverterExtension
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if raw == nil || decoder.Decode(&extension) != nil {
		return nil, fmt.Errorf("service %s: invalid x-kubernetes fields", name)
	}
	return &extension, nil
}

func extractKonverterExtension(service map[string]any, name string) (*applicationLogService, error) {
	extension, err := decodeKubernetesExtension(service, name)
	if err != nil || extension == nil {
		return nil, err
	}
	labels := map[string]string{}
	add := func(key, value string) {
		labels[key] = value
	}
	for id, connection := range extension.Connections {
		add("konverter.connect."+id+".service", connection.Service)
		add("konverter.connect."+id+".ports", connection.Ports)
	}
	if r := extension.Rollout; r != nil {
		add("konverter.rollout.strategy", r.Strategy)
		if r.MaxSurge != "" {
			add("konverter.rollout.max-surge", r.MaxSurge)
		}
		if r.MaxUnavailable != "" {
			add("konverter.rollout.max-unavailable", r.MaxUnavailable)
		}
		if r.MinReadySeconds != "" {
			add("konverter.rollout.min-ready-seconds", r.MinReadySeconds)
		}
	}
	if extension.HostNetwork != nil {
		if *extension.HostNetwork {
			add(projectinput.HostNetworkLabel, "true")
			add(projectinput.HostNetworkOptionalLabel, "true")
		} else {
			add(projectinput.HostNetworkLabel, "false")
			add(projectinput.HostNetworkOptionalLabel, "false")
		}
	}
	if extension.DisableTraefik != nil {
		if *extension.DisableTraefik {
			add(projectinput.DisableTraefikLabel, "true")
		} else {
			add(projectinput.DisableTraefikLabel, "false")
		}
	}
	if extension.DisableHomepage != nil {
		if *extension.DisableHomepage {
			add(projectinput.DisableHomepageDiscoveryLabel, "true")
		} else {
			add(projectinput.DisableHomepageDiscoveryLabel, "false")
		}
	}
	if extension.DeviceProfile != "" {
		add("konverter.device-profile", extension.DeviceProfile)
	}
	for key := range labels {
		switch existing := service["labels"].(type) {
		case map[string]any:
			for old := range existing {
				if strings.EqualFold(old, key) {
					return nil, fmt.Errorf("service %s: duplicate Konverter label and extension", name)
				}
			}
		case []any:
			for _, value := range existing {
				entry, _ := value.(string)
				old, _, _ := strings.Cut(entry, "=")
				if strings.EqualFold(old, key) {
					return nil, fmt.Errorf("service %s: duplicate Konverter label and extension", name)
				}
			}
		}
	}
	if len(labels) != 0 {
		switch existing := service["labels"].(type) {
		case nil:
			values := map[string]any{}
			for key, value := range labels {
				values[key] = value
			}
			service["labels"] = values
		case map[string]any:
			for key, value := range labels {
				existing[key] = value
			}
		case []any:
			for key, value := range labels {
				existing = append(existing, key+"="+value)
			}
			service["labels"] = existing
		default:
			return nil, fmt.Errorf("service %s: invalid labels", name)
		}
	}
	delete(service, "x-kubernetes")
	return extension.ApplicationLogging, nil
}
