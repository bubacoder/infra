package conversion

import (
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
)

func validateNetworkMode(name string, service types.ServiceConfig, options Options) error {
	if err := projectinput.ValidateHostNetworkAcknowledgement(name, service.NetworkMode, service.Labels); err != nil {
		return err
	}
	if service.NetworkMode != "host" {
		return validateNetworkNone(name, service, options)
	}
	invalid := func(message string) error {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".network_mode", Message: message}
	}
	if len(service.Networks) > 0 || len(service.Ports) > 0 {
		return invalid("network_mode host cannot declare Docker networks or ports mappings; listeners bind directly on the scheduled node")
	}
	for key := range service.Labels {
		if strings.HasPrefix(strings.ToLower(key), "konverter.connect.") {
			return invalid("host-networked callers cannot use ordinary Cilium Pod-identity connection grants; host policy requires separate configuration")
		}
	}
	return nil
}

func withoutWorkloadOptInLabels(labels types.Labels) types.Labels {
	remaining := types.Labels{}
	for key, value := range labels {
		if !strings.EqualFold(key, projectinput.HostNetworkLabel) && !strings.EqualFold(key, projectinput.HostNetworkOptionalLabel) && !strings.EqualFold(key, projectinput.DisableTraefikLabel) && !strings.EqualFold(key, projectinput.DisableHomepageDiscoveryLabel) && !strings.EqualFold(key, devicepolicy.Label) && !strings.HasPrefix(strings.ToLower(key), "konverter.rollout.") {
			remaining[key] = value
		}
	}
	return remaining
}
