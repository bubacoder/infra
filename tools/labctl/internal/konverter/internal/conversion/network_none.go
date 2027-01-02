package conversion

import (
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func validateNetworkNone(name string, service types.ServiceConfig, options Options) error {
	if service.NetworkMode == "" {
		return nil
	}
	invalid := func(message string) error {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".network_mode", Message: message}
	}
	if service.NetworkMode != "none" || networkMode(options) != "cilium" {
		return invalid("network_mode none requires --network-policy=cilium; host requires explicit acknowledgement; bridge and shared-container modes are not translated")
	}
	if len(service.Networks) > 0 || len(service.Ports) > 0 || len(service.Expose) > 0 {
		return invalid("network_mode none cannot declare network memberships, published ports or expose")
	}
	disabled, enableLabels := false, 0
	for key, value := range service.Labels {
		if strings.EqualFold(key, "traefik.enable") {
			enableLabels++
			disabled = strings.EqualFold(strings.TrimSpace(value), "false")
		}
	}
	disabled = disabled && enableLabels == 1
	for key, value := range service.Labels {
		if strings.EqualFold(key, projectinput.DisableTraefikLabel) && strings.EqualFold(strings.TrimSpace(value), "true") {
			disabled = true
		}
	}
	for key := range service.Labels {
		key = strings.ToLower(key)
		if strings.HasPrefix(key, "konverter.connect.") || (strings.HasPrefix(key, "traefik.") && !disabled) {
			return invalid("network_mode none cannot declare routing or connection grants")
		}
	}
	return nil
}

func networkNonePolicy(namespace, service string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy",
		"metadata": map[string]any{
			"name": hashedName("offline-"+service, namespace+"\x00"+service, 63), "namespace": namespace,
			"labels": map[string]any{"app.kubernetes.io/managed-by": "konverter"},
		},
		"spec": map[string]any{
			"description": "Pod-wide approximation of Compose network_mode none; deny overrides additive allows",
			"endpointSelector": map[string]any{"matchLabels": map[string]any{
				"app.kubernetes.io/name": namespace, "app.kubernetes.io/instance": kubeName(service),
			}},
			"ingressDeny": []any{map[string]any{"fromEntities": []any{"all"}}},
			"egressDeny":  []any{map[string]any{"toEntities": []any{"all"}}},
		},
	}}
}
