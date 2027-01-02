package conversion

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
)

// Result contains ordered resources and diagnostics for the caller to handle.
type Result struct {
	Objects     []runtime.Object
	Diagnostics []diagnostic.Diagnostic
}

// Options supplies explicit conversion policies and immutable input snapshots.
type Options struct {
	RequireForwardAuth map[string]string
	// AllowPodNetworking explicitly accepts that named Compose networks are not
	// attached, isolated, or given Docker DNS aliases by Kubernetes.
	AllowPodNetworking           bool
	NetworkPolicy                string
	PublishMode                  string
	LoadBalancer                 LoadBalancerOptions
	Input                        *projectinput.Metadata
	AllowUnsupported             bool
	SecretMappings               map[string]projectinput.SecretReference
	InitServices                 []string
	DependencyPolicy             string
	LoggingPolicy                string
	RecreateServices             []string
	AutomountServiceAccountToken bool
	TraefikNamespace             string
	TraefikPodSelector           map[string]string
	Storage                      StorageOptions
	NFSInventory                 *storageinventory.Inventory
	Namespace                    string
	WorkloadOverrides            map[string]WorkloadOverride
	IngressFrom                  map[string]map[string]string
	Devices                      devicepolicy.Options
	Access                       map[string]ServiceAccess
	Resources                    map[string]ServiceResources
	SecretEnvironment            map[string]map[string]projectinput.SecretReference
	HomepageDiscovery            bool
}

func validateConversionOptions(options Options) (string, string, error) {
	if err := options.Devices.Validate(); err != nil {
		return "", "", err
	}
	publishMode := options.PublishMode
	if publishMode == "" {
		publishMode = "loadbalancer"
	}
	if publishMode != "nodeport" && publishMode != "loadbalancer" {
		return "", "", fmt.Errorf("unknown publish mode")
	}
	if err := validateLoadBalancerIngressOptions(options, publishMode); err != nil {
		return "", "", err
	}
	mode := networkMode(options)
	if mode != "reject" && mode != "none" && mode != "cilium" {
		return "", "", fmt.Errorf("unknown network policy mode")
	}
	if err := validateTraefikIngressOptions(options); err != nil {
		return "", "", err
	}
	if options.DependencyPolicy != "" && options.DependencyPolicy != "reject" && options.DependencyPolicy != "app-retry" {
		return "", "", fmt.Errorf("unknown dependency policy")
	}
	if options.LoggingPolicy != "" && options.LoggingPolicy != "reject" && options.LoggingPolicy != "cluster" {
		return "", "", fmt.Errorf("unknown logging policy")
	}
	return publishMode, mode, nil
}
