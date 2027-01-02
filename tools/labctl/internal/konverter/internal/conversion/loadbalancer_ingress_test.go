package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func cidrOption(cidr string) LoadBalancerOptions { return LoadBalancerOptions{AllowedCIDR: &cidr} }

func TestLoadBalancerCIDRFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/loadbalancer.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata, LoadBalancer: cidrOption("192.0.2.0/24")}
	result, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	policies := map[string]*unstructured.Unstructured{}
	for _, object := range result.Objects {
		if service, ok := object.(*corev1.Service); ok && service.Spec.ExternalTrafficPolicy != "" {
			t.Fatal("CIDR configuration must not infer a traffic policy")
		}
		if policy, ok := object.(*unstructured.Unstructured); ok && policy.GetKind() == "CiliumNetworkPolicy" {
			policies[policy.GetName()] = policy
		}
	}
	if len(policies) != 2 {
		t.Fatal("expected one grant per published workload")
	}
	wantPorts := map[string][]any{
		"dns":  {map[string]any{"port": "5353", "protocol": "TCP"}, map[string]any{"port": "5353", "protocol": "UDP"}},
		"mqtt": {map[string]any{"port": "1883", "protocol": "TCP"}, map[string]any{"port": "8883", "protocol": "TCP"}, map[string]any{"port": "9001", "protocol": "TCP"}, map[string]any{"port": "10001", "protocol": "UDP"}},
	}
	for workload, expected := range wantPorts {
		policy := policies["loadbalancer-"+workload]
		if policy == nil || policy.GetNamespace() != bundle.Project.Name {
			t.Fatal("policy identity missing")
		}
		spec := policy.Object["spec"].(map[string]any)
		selector := spec["endpointSelector"].(map[string]any)["matchLabels"]
		if !reflect.DeepEqual(selector, map[string]any{"app.kubernetes.io/name": bundle.Project.Name, "app.kubernetes.io/instance": workload}) {
			t.Fatalf("wrong workload selector: %#v", selector)
		}
		if _, exists := spec["egress"]; exists {
			t.Fatal("egress permission inferred")
		}
		ingress := spec["ingress"].([]any)
		if len(ingress) != 1 {
			t.Fatal("unexpected ingress rules")
		}
		rule := ingress[0].(map[string]any)
		if len(rule) != 2 || !reflect.DeepEqual(rule["fromCIDR"], []any{"192.0.2.0/24"}) {
			t.Fatal("CIDR broadened or endpoint/host bypass added")
		}
		ports := rule["toPorts"].([]any)[0].(map[string]any)["ports"]
		if !reflect.DeepEqual(ports, expected) {
			t.Fatalf("unpublished ports granted or frontend substituted for target: %#v", ports)
		}
	}
	again, err := ConvertWithOptions(bundle.Project, options)
	if err != nil || !reflect.DeepEqual(result, again) {
		t.Fatal("nondeterministic CIDR grant")
	}
	options.LoadBalancer = LoadBalancerOptions{}
	without, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range without.Objects {
		if object.GetObjectKind().GroupVersionKind().Kind == "CiliumNetworkPolicy" {
			t.Fatal("CIDR grant inferred without configuration")
		}
	}
}

func TestLoadBalancerCIDRValidation(t *testing.T) {
	for _, cidr := range []string{"", " ", "192.0.2.0", "192.0.2.1/24", "192.0.2.0/33", "192.0.2.0/24 ", "192.0.2.0/24,198.51.100.0/24", "2001:db8::1/64", "::ffff:192.0.2.0/120"} {
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(combinedPortProject(), Options{NetworkPolicy: "cilium", LoadBalancer: cidrOption(cidr), AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("invalid CIDR accepted: %q", cidr)
			}
		}
	}
	for _, mode := range []string{"none", "reject"} {
		if result, err := ConvertWithOptions(combinedPortProject(), Options{NetworkPolicy: mode, LoadBalancer: cidrOption("192.0.2.0/24"), AllowUnsupported: true}); err == nil || len(result.Objects) != 0 {
			t.Fatal("CIDR setting ignored without Cilium")
		}
	}
	if result, err := ConvertWithOptions(combinedPortProject(), Options{NetworkPolicy: "cilium", PublishMode: "nodeport", LoadBalancer: cidrOption("192.0.2.0/24")}); err == nil || len(result.Objects) != 0 {
		t.Fatal("CIDR setting ignored in NodePort mode")
	}
}

func TestLoadBalancerCIDRTargetDedupAndIPv6(t *testing.T) {
	project := combinedPortProject()
	service := project.Services["worker"]
	service.Ports = []types.ServicePortConfig{{Target: 2222, Published: "32222"}, {Target: 2222, Published: "32223"}}
	project.Services["worker"] = service
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", LoadBalancer: cidrOption("2001:db8::/64")})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if policy, ok := object.(*unstructured.Unstructured); ok && strings.HasPrefix(policy.GetName(), "loadbalancer-") {
			rule := policy.Object["spec"].(map[string]any)["ingress"].([]any)[0].(map[string]any)
			if !reflect.DeepEqual(rule["fromCIDR"], []any{"2001:db8::/64"}) || len(rule["toPorts"].([]any)[0].(map[string]any)["ports"].([]any)) != 1 {
				t.Fatal("IPv6 changed or target not deduplicated")
			}
			return
		}
	}
	t.Fatal("missing policy")
}

func TestLoadBalancerCIDRDoesNotGrantExposeOnlyWorkloads(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"53"}}})
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", LoadBalancer: cidrOption("192.0.2.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if object.GetObjectKind().GroupVersionKind().Kind == "CiliumNetworkPolicy" {
			t.Fatal("expose-only workload was granted LAN ingress")
		}
		if service, ok := object.(*corev1.Service); ok && service.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Fatal("internal Service changed type")
		}
	}
}
