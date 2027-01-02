package konverter

import (
	"bytes"
	"fmt"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/regularfile"
	"io"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/conversion"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
	"go.yaml.in/yaml/v4"
)

// loadCLIConfigs combines disjoint top-level sections; version appears in every
// file and each referenced inventory is relative to the file declaring it.
func loadCLIConfigs(paths []string) (cliConfig, error) {
	var combined cliConfig
	seen := map[string]bool{}
	var createClaims *bool
	for _, path := range paths {
		data, err := regularfile.Read(path)
		if err != nil {
			return combined, err
		}
		config, err := parseCLIConfig(data)
		if err != nil {
			return combined, err
		}
		var fields map[string]yaml.Node
		if err := yaml.Unmarshal(data, &fields); err != nil {
			return combined, err
		}
		if _, ok := fields["requireForwardAuth"]; ok && len(config.RequireForwardAuth) == 0 {
			return combined, fmt.Errorf("requireForwardAuth requires a service and hostname")
		}
		if _, ok := fields["ingressFrom"]; ok && len(config.IngressFrom) == 0 {
			return combined, fmt.Errorf("ingressFrom requires a destination; revoke with an empty caller map for that destination")
		}
		if node, ok := fields["storage"]; ok {
			var presence struct {
				CreateClaims *bool `yaml:"createClaims"`
			}
			if err := node.Decode(&presence); err != nil {
				return combined, fmt.Errorf("invalid storage claim creation setting")
			}
			createClaims = presence.CreateClaims
		}
		dst := reflect.ValueOf(&combined).Elem()
		src := reflect.ValueOf(config)
		for i := 0; i < dst.NumField(); i++ {
			key := strings.Split(dst.Type().Field(i).Tag.Get("yaml"), ",")[0]
			if key == "version" {
				combined.Version = 1
				continue
			}
			if _, ok := fields[key]; !ok {
				continue
			}
			if seen[key] {
				return combined, fmt.Errorf("config files must not repeat top-level setting %q", key)
			}
			seen[key] = true
			dst.Field(i).Set(src.Field(i))
			if key == "secretEnvironment" && combined.SecretEnvironment == nil {
				combined.SecretEnvironment = map[string]map[string]projectinput.SecretReference{}
			}
		}
		if config.NFSInventory != nil && !filepath.IsAbs(*config.NFSInventory) {
			p := filepath.Join(filepath.Dir(path), *config.NFSInventory)
			combined.NFSInventory = &p
		}
		if config.NamespaceRoot != nil && !filepath.IsAbs(*config.NamespaceRoot) {
			p := filepath.Join(filepath.Dir(path), *config.NamespaceRoot)
			combined.NamespaceRoot = &p
		}
	}
	if combined.StorageDefaults != nil {
		if len(combined.Storage.AutoBindRoots) == 0 {
			combined.Storage.AutoBindRoots = combined.StorageDefaults.AutoBindRoots
		}
		if createClaims == nil && combined.StorageDefaults.CreateClaims != nil {
			combined.Storage.CreateClaims = *combined.StorageDefaults.CreateClaims
		}
		size := combined.StorageDefaults.DefaultSize
		if size == "" {
			size = "1Gi"
		}
		check := conversion.StorageOptions{CreateClaims: true, DefaultSize: size, StorageClass: combined.StorageDefaults.StorageClass}
		if err := check.Validate(); err != nil {
			return combined, err
		}
		if combined.Storage.CreateClaims {
			if combined.Storage.StorageClass == "" {
				combined.Storage.StorageClass = combined.StorageDefaults.StorageClass
			}
			if combined.Storage.DefaultSize == "" {
				combined.Storage.DefaultSize = combined.StorageDefaults.DefaultSize
			}
		}
	}
	if err := combined.Storage.Validate(); err != nil {
		return combined, err
	}
	return combined, nil
}

// CLI configuration is loaded only at the input boundary, never by conversion.
type cliConfig struct {
	RequireForwardAuth map[string]string                                  `yaml:"requireForwardAuth"`
	Version            int                                                `yaml:"version"`
	StackProfile       *stackProfileOptions                               `yaml:"stackProfile"`
	SecretEnvironment  map[string]map[string]projectinput.SecretReference `yaml:"secretEnvironment"`
	HomepageDiscovery  bool                                               `yaml:"homepageDiscovery"`
	NetworkPolicy      *string                                            `yaml:"networkPolicy"`
	PublishMode        *string                                            `yaml:"publishMode"`
	Storage            conversion.StorageOptions                          `yaml:"storage"`
	StorageDefaults    *struct {
		StorageClass  string   `yaml:"storageClass"`
		DefaultSize   string   `yaml:"defaultSize"`
		CreateClaims  *bool    `yaml:"createClaims"`
		AutoBindRoots []string `yaml:"autoBindRoots"`
	} `yaml:"storageDefaults"`
	NFSInventory      *string                                `yaml:"nfsInventory"`
	Namespace         *string                                `yaml:"namespace"`
	NamespaceRoot     *string                                `yaml:"namespaceRoot"`
	WorkloadOverrides map[string]conversion.WorkloadOverride `yaml:"workloadOverrides"`
	IngressFrom       map[string]map[string]string           `yaml:"ingressFrom"`
	LoadBalancer      conversion.LoadBalancerOptions         `yaml:"loadBalancer"`
	Devices           devicepolicy.Options                   `yaml:"devices"`
	Traefik           struct {
		Namespace   string            `yaml:"namespace"`
		PodSelector map[string]string `yaml:"podSelector"`
	} `yaml:"traefik"`
}

func loadNFSInventory(path string) (storageinventory.Inventory, error) {
	var inventory storageinventory.Inventory
	data, err := regularfile.Read(path)
	if err != nil {
		return inventory, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&inventory); err != nil {
		return inventory, fmt.Errorf("invalid NFS inventory: expected versioned YAML with known fields")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return inventory, fmt.Errorf("NFS inventory must contain exactly one YAML document")
	}
	if err := inventory.Validate(); err != nil {
		return inventory, err
	}
	return inventory, nil
}

func loadCLIConfig(path string) (cliConfig, error) {
	data, err := regularfile.Read(path)
	if err != nil {
		return cliConfig{}, err
	}
	return parseCLIConfig(data)
}

func parseCLIConfig(data []byte) (cliConfig, error) {
	var config cliConfig
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return config, fmt.Errorf("invalid converter config: expected versioned YAML with known fields")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return config, fmt.Errorf("converter config must contain exactly one YAML document")
	}
	if config.Version != 1 {
		return config, fmt.Errorf("converter config version must be 1")
	}
	if config.StackProfile != nil {
		if err := config.StackProfile.validate(); err != nil {
			return config, err
		}
	}
	if config.NFSInventory != nil && *config.NFSInventory == "" {
		return config, fmt.Errorf("nfsInventory must name a nonempty file path")
	}
	if config.Namespace != nil && *config.Namespace == "" {
		return config, fmt.Errorf("namespace must be a nonempty Kubernetes namespace")
	}
	if config.NamespaceRoot != nil && *config.NamespaceRoot == "" {
		return config, fmt.Errorf("namespaceRoot must name a nonempty directory")
	}
	if config.NetworkPolicy != nil && *config.NetworkPolicy != "cilium" && *config.NetworkPolicy != "none" && *config.NetworkPolicy != "reject" {
		return config, fmt.Errorf("config networkPolicy must be cilium, reject or none")
	}
	if err := config.LoadBalancer.Validate(); err != nil {
		return config, err
	}
	if err := config.Devices.Validate(); err != nil {
		return config, err
	}
	if config.PublishMode != nil && *config.PublishMode != "nodeport" && *config.PublishMode != "loadbalancer" {
		return config, fmt.Errorf("config publishMode must be nodeport or loadbalancer")
	}
	return config, nil
}
