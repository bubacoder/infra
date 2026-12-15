package konverter

import (
	"fmt"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

func defaultOptions() cliOptions {
	return cliOptions{
		env:              environment{},
		traefikSelector:  map[string]string{},
		secretMappings:   map[string]projectinput.SecretReference{},
		devicePolicy:     "reject",
		networkPolicy:    "cilium",
		publishMode:      "loadbalancer",
		dependencyPolicy: "reject",
		loggingPolicy:    "reject",
	}
}

func (o *cliOptions) applyConfig(config cliConfig, explicit map[string]bool) {
	if !explicit["network-policy"] && config.NetworkPolicy != nil {
		o.networkPolicy = *config.NetworkPolicy
	}
	if !explicit["publish-mode"] && config.PublishMode != nil {
		o.publishMode = *config.PublishMode
	}
	if !explicit["device-policy"] {
		o.devicePolicy = config.Devices.Mode()
	}
	if !explicit["traefik-namespace"] {
		o.traefikNamespace = config.Traefik.Namespace
	}
	// Replace rather than merge selectors, avoiding accidental mixed identities.
	if !explicit["traefik-pod-selector"] {
		o.traefikSelector = config.Traefik.PodSelector
	}
}

func (o cliOptions) validatePolicies() error {
	if o.networkPolicy != "reject" && o.networkPolicy != "none" && o.networkPolicy != "cilium" {
		return fmt.Errorf("--network-policy must be cilium, reject or none")
	}
	if o.publishMode != "nodeport" && o.publishMode != "loadbalancer" {
		return fmt.Errorf("--publish-mode must be nodeport or loadbalancer")
	}
	if o.devicePolicy != "reject" && o.devicePolicy != "disabled" && o.devicePolicy != "enabled" {
		return fmt.Errorf("--device-policy must be reject, disabled or enabled")
	}
	if (o.dependencyPolicy != "reject" && o.dependencyPolicy != "app-retry") ||
		(o.loggingPolicy != "reject" && o.loggingPolicy != "cluster") {
		return fmt.Errorf("dependency policy must be reject/app-retry; logging policy must be reject/cluster")
	}
	return nil
}
