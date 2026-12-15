package conversion

import (
	"fmt"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

func validateTraefikIngressOptions(options Options) error {
	if options.TraefikNamespace == "" && len(options.TraefikPodSelector) == 0 {
		return nil
	}
	if networkMode(options) != "cilium" || len(validation.IsDNS1123Label(options.TraefikNamespace)) != 0 || len(options.TraefikPodSelector) == 0 {
		return fmt.Errorf("Traefik ingress trust requires --network-policy=cilium, a valid --traefik-namespace and at least one --traefik-pod-selector KEY=VALUE; no namespace-wide trust is inferred")
	}
	for key, value := range options.TraefikPodSelector {
		if len(validation.IsQualifiedName(key)) != 0 || value == "" || len(validation.IsValidLabelValue(value)) != 0 || key == "io.kubernetes.pod.namespace" {
			return fmt.Errorf("Traefik Pod selectors require valid nonempty Kubernetes label equality pairs; Cilium source prefixes and namespace-identity overrides are forbidden")
		}
	}
	return nil
}

func traefikIngressPolicy(name, namespace string, selectors map[string]string, routes []traefikRoute, options Options) *unstructured.Unstructured {
	peer := map[string]any{"k8s:io.kubernetes.pod.namespace": options.TraefikNamespace}
	for key, value := range options.TraefikPodSelector {
		peer["k8s:"+key] = value
	}
	backend := map[string]any{}
	for key, value := range selectors {
		backend[key] = value
	}
	var ports []any
	for _, port := range routedTCPPorts(routes) {
		ports = append(ports, map[string]any{"port": strconv.Itoa(int(port)), "protocol": "TCP"})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy",
		"metadata": map[string]any{"name": kubeName("traefik-" + name), "namespace": namespace, "labels": map[string]any{"app.kubernetes.io/managed-by": "konverter"}},
		"spec": map[string]any{
			"description":      "Explicit controller ingress to routed backend TCP port",
			"endpointSelector": map[string]any{"matchLabels": backend},
			"ingress": []any{map[string]any{
				"fromEndpoints": []any{map[string]any{"matchLabels": peer}},
				"toPorts":       []any{map[string]any{"ports": ports}},
			}},
		},
	}}
}
