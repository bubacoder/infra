package conversion

import (
	"context"
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestTraefikIngressPolicyFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-ingress-policy.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata}
		if enabled {
			options.TraefikNamespace = "synthetic-controller"
			options.TraefikPodSelector = map[string]string{"app.kubernetes.io/name": "synthetic-traefik", "component": "ingress"}
		}
		before := map[string]string{}
		for key, value := range options.TraefikPodSelector {
			before[key] = value
		}
		result, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, object := range result.Objects {
			policy, ok := object.(*unstructured.Unstructured)
			if !ok || policy.GetName() != "traefik-web" {
				continue
			}
			found++
			selector, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "endpointSelector", "matchLabels")
			if selector["app.kubernetes.io/instance"] != "web" || selector["app.kubernetes.io/name"] != bundle.Project.Name || len(selector) != 2 {
				t.Fatal("must select only routed backend Pod identity")
			}
			rules, _, _ := unstructured.NestedSlice(policy.Object, "spec", "ingress")
			want := []any{map[string]any{
				"fromEndpoints": []any{map[string]any{"matchLabels": map[string]any{"k8s:io.kubernetes.pod.namespace": "synthetic-controller", "k8s:app.kubernetes.io/name": "synthetic-traefik", "k8s:component": "ingress"}}},
				"toPorts":       []any{map[string]any{"ports": []any{map[string]any{"port": "18081", "protocol": "TCP"}}}},
			}}
			if !reflect.DeepEqual(rules, want) {
				t.Fatalf("ingress grant widened or changed: %#v", rules)
			}
			if _, exists := policy.Object["spec"].(map[string]any)["egress"]; exists {
				t.Fatal("must not modify egress")
			}
		}
		if (enabled && found != 1) || (!enabled && found != 0) {
			t.Fatal("policy must be explicitly opted in and route-specific")
		}
		if enabled && !reflect.DeepEqual(before, options.TraefikPodSelector) {
			t.Fatal("selector input mutated")
		}
		again, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		first, _ := manifest.Encode(result.Objects)
		second, _ := manifest.Encode(again.Objects)
		if string(first) != string(second) {
			t.Fatal("policy output is not deterministic")
		}
	}
}

func TestTraefikIngressPolicyInvalidOptions(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}})
	for _, options := range []Options{
		{NetworkPolicy: "cilium", TraefikNamespace: "controller"},
		{NetworkPolicy: "cilium", TraefikPodSelector: map[string]string{"app": "traefik"}},
		{NetworkPolicy: "none", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"app": "traefik"}},
		{NetworkPolicy: "cilium", TraefikNamespace: "Bad.Name", TraefikPodSelector: map[string]string{"app": "traefik"}},
		{NetworkPolicy: "cilium", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"k8s:app": "traefik"}},
		{NetworkPolicy: "cilium", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"app": ""}},
		{NetworkPolicy: "cilium", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"app": "bad/value"}},
		{NetworkPolicy: "cilium", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"io.kubernetes.pod.namespace": "other"}},
	} {
		for _, partial := range []bool{false, true} {
			options.AllowUnsupported = partial
			result, err := ConvertWithOptions(project, options)
			if err == nil || len(result.Objects) != 0 {
				t.Fatal("invalid trust declaration must fail atomically")
			}
		}
	}
}

func TestTraefikIngressDoesNotIntroduceImplicitIsolation(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: types.Labels{"traefik.enable": "true", "traefik.http.routers.web.rule": "Host(`synthetic.example.invalid`)", "traefik.http.services.web.loadbalancer.server.port": "80"}}})
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", TraefikNamespace: "controller", TraefikPodSelector: map[string]string{"app": "traefik"}})
	if err == nil || len(result.Objects) != 0 {
		t.Fatal("must not introduce isolation without an explicit Compose network")
	}
}
