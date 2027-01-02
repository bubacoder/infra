package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestHostNetworkAcknowledgedFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/network-host.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		for _, mode := range []string{"cilium", "none", "reject"} {
			options := Options{NetworkPolicy: mode, AllowUnsupported: partial, Input: &bundle.Metadata}
			result, err := ConvertWithOptions(bundle.Project, options)
			if err != nil {
				t.Fatal(err)
			}
			found, warned := false, false
			for _, obj := range result.Objects {
				if deployment, ok := obj.(*appsv1.Deployment); ok {
					pod := deployment.Spec.Template.Spec
					found = pod.HostNetwork && pod.DNSPolicy == corev1.DNSClusterFirstWithHostNet
					if pod.HostPID || (pod.Containers[0].SecurityContext != nil && pod.Containers[0].SecurityContext.Privileged != nil) || len(pod.Containers[0].Ports) != 0 {
						t.Fatal("host networking must not infer privilege, host PID or host ports")
					}
					if _, exists := deployment.Spec.Template.Labels["konverter.host-network"]; exists {
						t.Fatal("acknowledgement must be consumed, not copied to Kubernetes labels")
					}
				}
				if _, ok := obj.(*unstructured.Unstructured); ok {
					t.Fatal("host networking must not infer ordinary Pod policies")
				}
			}
			for _, d := range result.Diagnostics {
				if d.Code == "security" && d.Path == "services.sync.network_mode" && strings.Contains(d.Message, "node") {
					warned = true
				}
			}
			if !found || !warned {
				t.Fatal("missing acknowledged host networking or security warning")
			}
			again, err := ConvertWithOptions(bundle.Project, options)
			if err != nil || !reflect.DeepEqual(result, again) || bundle.Project.Services["sync"].Labels["konverter.host-network"] != "true" {
				t.Fatal("host conversion must be deterministic and immutable")
			}
		}
	}
}

func TestHostNetworkRequiresAcknowledgement(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, service := range []types.ServiceConfig{
			{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host"}},
			{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host", Labels: types.Labels{"konverter.host-network": "false"}}},
			{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", Labels: types.Labels{"konverter.host-network": "true"}}},
			{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "none", Labels: types.Labels{"konverter.host-network": "true"}}},
			{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host", Labels: types.Labels{"konverter.host-network": "true", "Konverter.Host-Network": "true"}}},
		} {
			if _, err := ConvertWithOptions(projectWith(service), Options{NetworkPolicy: "cilium", AllowUnsupported: partial}); err == nil {
				t.Fatal("missing, invalid, stray or duplicate acknowledgement accepted")
			}
		}
	}
}

func TestHostNetworkInitializerAgreement(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, modes := range [][2]string{{"host", "host"}, {"host", ""}, {"", "host"}, {"host", "none"}, {"none", "host"}} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
			project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic-init:1", Command: types.ShellCommand{"true"}}}
			for index, target := range []string{"prepare", "worker"} {
				service := project.Services[target]
				service.NetworkMode = modes[index]
				if service.NetworkMode == "host" {
					service.Labels = types.Labels{"konverter.host-network": "true"}
				}
				project.Services[target] = service
			}
			result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", InitServices: []string{"prepare"}, AllowUnsupported: partial})
			if modes[0] != modes[1] {
				if err == nil || !strings.Contains(err.Error(), "mixed") {
					t.Fatalf("mixed Pod must fail: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, obj := range result.Objects {
				if deployment, ok := obj.(*appsv1.Deployment); ok {
					pod := deployment.Spec.Template.Spec
					if !pod.HostNetwork || pod.DNSPolicy != corev1.DNSClusterFirstWithHostNet || len(pod.InitContainers) != 1 {
						t.Fatal("host initializer must share explicitly acknowledged host Pod")
					}
				}
			}
		}
	}
}

func TestHostNetworkConflictingSettings(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, mutate := range []func(*types.ServiceConfig){
			func(s *types.ServiceConfig) { s.Ports = []types.ServicePortConfig{{Target: 8080, Published: "8080"}} },
			func(s *types.ServiceConfig) { s.Networks = map[string]*types.ServiceNetworkConfig{"lan": nil} },
			func(s *types.ServiceConfig) {
				s.Labels["konverter.connect.backend.service"] = "other/worker"
				s.Labels["konverter.connect.backend.ports"] = "8080/tcp"
			},
		} {
			service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host", Labels: types.Labels{"konverter.host-network": "true"}}}
			mutate(&service)
			_, err := ConvertWithOptions(projectWith(service), Options{NetworkPolicy: "cilium", AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "network_mode") {
				t.Fatalf("conflicting host setting accepted: %v", err)
			}
		}
	}
}

func TestHostNetworkRoutedServiceWithoutPodGrants(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host", Labels: types.Labels{
		"konverter.host-network": "true", "traefik.enable": "true",
		"traefik.http.routers.web.rule":                      "Host(`synthetic.example.invalid`)",
		"traefik.http.services.web.loadbalancer.server.port": "8080",
	}}, WorkloadSpec: types.WorkloadSpec{Expose: []string{"8080"}}})
	for _, partial := range []bool{false, true} {
		options := Options{NetworkPolicy: "cilium", AllowUnsupported: partial}
		result, err := ConvertWithOptions(project, options)
		if err != nil {
			t.Fatal(err)
		}
		foundService, foundRoute := false, false
		for _, obj := range result.Objects {
			if service, ok := obj.(*corev1.Service); ok {
				foundService = service.Spec.Type == corev1.ServiceTypeClusterIP
			}
			if custom, ok := obj.(*unstructured.Unstructured); ok {
				if custom.GetKind() == "CiliumNetworkPolicy" {
					t.Fatal("host routing must not infer Pod grants")
				}
			}
			if _, ok := obj.(*ingressRoute); ok {
				foundRoute = true
			}
		}
		if !foundService || !foundRoute {
			t.Fatal("host routing should retain explicit internal Service/route")
		}
		options.TraefikNamespace = "kube-system"
		options.TraefikPodSelector = map[string]string{"app": "traefik"}
		if _, err := ConvertWithOptions(project, options); err == nil || !strings.Contains(err.Error(), "host-networked routing") {
			t.Fatalf("Pod ingress grants for host networking must fail: %v", err)
		}
	}
}

func TestHostNetworkDoesNotChangeSiblingPodNetworking(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "host", Labels: types.Labels{"konverter.host-network": "true"}}})
	project.Services["connected"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", Networks: map[string]*types.ServiceNetworkConfig{"lan": nil}}}
	project.Networks = types.Networks{"lan": {}}
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	foundSibling, foundPolicy := false, false
	for _, obj := range result.Objects {
		if deployment, ok := obj.(*appsv1.Deployment); ok {
			if deployment.Name == "connected" {
				foundSibling = true
				if deployment.Spec.Template.Spec.HostNetwork || deployment.Spec.Template.Spec.DNSPolicy == corev1.DNSClusterFirstWithHostNet || deployment.Spec.Template.Labels["network.lan"] != "true" {
					t.Fatal("host opt-in leaked to sibling Pod")
				}
			} else if deployment.Spec.Template.Labels["network.lan"] != "" {
				t.Fatal("host Pod must not gain network membership")
			}
		}
		if policy, ok := obj.(*unstructured.Unstructured); ok {
			foundPolicy = true
			selector, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "endpointSelector", "matchLabels")
			if !reflect.DeepEqual(selector, map[string]string{"network.lan": "true"}) {
				t.Fatal("sibling policy must remain membership-scoped")
			}
		}
	}
	if !foundSibling || !foundPolicy {
		t.Fatal("missing ordinary sibling Pod or policy")
	}
}
