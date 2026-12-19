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

func TestNetworkNoneFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/network-none.yaml", NetworkPolicy: "cilium", InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		options := Options{NetworkPolicy: "cilium", InitServices: []string{"prepare"}, Input: &bundle.Metadata, AllowUnsupported: partial}
		result, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		policies, deployments := 0, 0
		for _, obj := range result.Objects {
			switch obj := obj.(type) {
			case *appsv1.Deployment:
				deployments++
				if len(obj.Spec.Template.Spec.InitContainers) != 1 || obj.Spec.Template.Spec.HostNetwork {
					t.Fatal("expected shared isolated Pod with one initializer")
				}
			case *unstructured.Unstructured:
				if obj.GetKind() != "CiliumNetworkPolicy" {
					t.Fatal("unexpected custom object")
				}
				policies++
				spec := obj.Object["spec"].(map[string]any)
				if !reflect.DeepEqual(spec["endpointSelector"], map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "synthetic-offline", "app.kubernetes.io/instance": "worker"}}) ||
					!reflect.DeepEqual(spec["ingressDeny"], []any{map[string]any{"fromEntities": []any{"all"}}}) ||
					!reflect.DeepEqual(spec["egressDeny"], []any{map[string]any{"toEntities": []any{"all"}}}) || spec["ingress"] != nil || spec["egress"] != nil {
					t.Fatalf("expected exact workload deny-all policy: %#v", spec)
				}
			}
		}
		if policies != 1 || deployments != 1 || len(result.Objects) != 3 {
			t.Fatal("only the consumer Pod needs a deny policy")
		}
		again, err := ConvertWithOptions(bundle.Project, options)
		if err != nil || !reflect.DeepEqual(result, again) {
			t.Fatal("non-deterministic none conversion")
		}
		if bundle.Project.Services["worker"].NetworkMode != "none" {
			t.Fatal("input mutated")
		}
	}
}

func TestNetworkNoneDirectRestrictions(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, mode := range []string{"none", "reject", ""} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "none"}})
			if _, err := ConvertWithOptions(project, Options{NetworkPolicy: mode, AllowUnsupported: partial}); err == nil || !strings.Contains(err.Error(), "network_mode") {
				t.Fatalf("none must require Cilium: %v", err)
			}
		}
		for _, value := range []string{"host", "bridge", "service:worker", "container:worker"} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: value}})
			if _, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", AllowUnsupported: partial}); err == nil {
				t.Fatal("unsupported network mode accepted")
			}
		}
		for _, initNone := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
			project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic-init:1", Command: types.ShellCommand{"true"}}}
			target := "worker"
			if initNone {
				target = "prepare"
			}
			service := project.Services[target]
			service.NetworkMode = "none"
			project.Services[target] = service
			_, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", InitServices: []string{"prepare"}, AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "mixed") {
				t.Fatalf("mixed Pod must fail: %v", err)
			}
		}
	}
}

func TestNetworkNoneConflictingSettings(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, mutate := range []func(*types.ServiceConfig){
			func(s *types.ServiceConfig) { s.Networks = map[string]*types.ServiceNetworkConfig{"default": nil} },
			func(s *types.ServiceConfig) { s.Ports = []types.ServicePortConfig{{Target: 8080, Published: "8080"}} },
			func(s *types.ServiceConfig) { s.Expose = []string{"8080"} },
			func(s *types.ServiceConfig) { s.Labels = types.Labels{"traefik.enable": "true"} },
			func(s *types.ServiceConfig) {
				s.Labels = types.Labels{"konverter.connect.backend.service": "other/worker", "konverter.connect.backend.ports": "8080/tcp"}
			},
		} {
			service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "none"}}
			mutate(&service)
			_, err := ConvertWithOptions(projectWith(service), Options{NetworkPolicy: "cilium", AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "network_mode") {
				t.Fatalf("conflicting declaration accepted: %v", err)
			}
		}
	}
}

func TestNetworkNoneAllowsExplicitlyDisabledTraefikLabels(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "none"}}
	service.Labels = types.Labels{
		"traefik.enable":                                        "false",
		"traefik.http.routers.worker.rule":                      "Host(`worker.example.invalid`)",
		"traefik.http.services.worker.loadbalancer.server.port": "8080",
	}
	result, err := ConvertWithOptions(projectWith(service), Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range result.Objects {
		if _, ok := obj.(*corev1.Service); ok {
			t.Fatal("disabled route produced a Service")
		}
		if object, ok := obj.(*unstructured.Unstructured); ok && object.GetKind() != "CiliumNetworkPolicy" {
			t.Fatalf("disabled route produced %s", object.GetKind())
		}
	}
}

func TestNetworkNoneDoesNotIsolateSeparateNetworkedPod(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", NetworkMode: "none"}})
	project.Services["connected"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1"}}
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	policies := 0
	for _, obj := range result.Objects {
		if policy, ok := obj.(*unstructured.Unstructured); ok {
			policies++
			selector, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "endpointSelector", "matchLabels")
			if selector["app.kubernetes.io/instance"] != "worker" {
				t.Fatal("none policy must not select sibling Pods")
			}
		}
	}
	if policies != 1 {
		t.Fatal("expected only one isolated workload policy")
	}
}
