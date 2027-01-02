package conversion

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// LoadBalancerOptions grants explicit source trust, never discovers the LAN.
type LoadBalancerOptions struct {
	AllowedCIDR           *string `yaml:"allowedCIDR"`
	ExternalTrafficPolicy *string `yaml:"externalTrafficPolicy"`
}

func (options LoadBalancerOptions) Validate() error {
	if options.ExternalTrafficPolicy != nil && *options.ExternalTrafficPolicy != "Local" && *options.ExternalTrafficPolicy != "Cluster" {
		return fmt.Errorf("loadBalancer.externalTrafficPolicy must be Local or Cluster")
	}
	if options.AllowedCIDR == nil {
		return nil
	}
	prefix, err := netip.ParsePrefix(*options.AllowedCIDR)
	if err != nil || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
		return fmt.Errorf("loadBalancer.allowedCIDR must be a nonempty canonical IPv4 or IPv6 network CIDR; host bits, mapped IPv4 and lists are unsupported")
	}
	return nil
}

func validateLoadBalancerIngressOptions(options Options, publishMode string) error {
	if err := options.LoadBalancer.Validate(); err != nil {
		return err
	}
	if options.LoadBalancer.AllowedCIDR != nil && (networkMode(options) != "cilium" || publishMode != "loadbalancer") {
		return fmt.Errorf("loadBalancer.allowedCIDR requires network-policy=cilium and publish-mode=loadbalancer; ingress trust is never silently omitted")
	}
	if options.LoadBalancer.ExternalTrafficPolicy != nil && publishMode != "loadbalancer" {
		return fmt.Errorf("loadBalancer.externalTrafficPolicy requires publish-mode=loadbalancer; traffic handling is never silently omitted")
	}
	return nil
}

func loadBalancerIngressPolicy(name, namespace string, service *corev1.Service, cidr string) *unstructured.Unstructured {
	selector := map[string]any{}
	for key, value := range service.Spec.Selector {
		selector[key] = value
	}
	// Cilium evaluates the Pod destination after Service translation. Grant the
	// target, not the frontend port, deduplicating shared backend mappings.
	type backend struct {
		port     int32
		protocol corev1.Protocol
	}
	unique := map[backend]bool{}
	for _, port := range service.Spec.Ports {
		unique[backend{port.TargetPort.IntVal, port.Protocol}] = true
	}
	backends := make([]backend, 0, len(unique))
	for port := range unique {
		backends = append(backends, port)
	}
	sort.Slice(backends, func(i, j int) bool {
		if backends[i].port != backends[j].port {
			return backends[i].port < backends[j].port
		}
		return backends[i].protocol < backends[j].protocol
	})
	ports := make([]any, 0, len(backends))
	for _, port := range backends {
		ports = append(ports, map[string]any{"port": strconv.Itoa(int(port.port)), "protocol": string(port.protocol)})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy",
		"metadata": map[string]any{"name": kubeName("loadbalancer-" + name), "namespace": namespace, "labels": map[string]any{"app.kubernetes.io/managed-by": "konverter"}},
		"spec": map[string]any{
			"description":      "Explicit CIDR ingress to LoadBalancer-published backend ports",
			"endpointSelector": map[string]any{"matchLabels": selector},
			"ingress": []any{map[string]any{
				"fromCIDR": []any{cidr},
				"toPorts":  []any{map[string]any{"ports": ports}},
			}},
		},
	}}
}
