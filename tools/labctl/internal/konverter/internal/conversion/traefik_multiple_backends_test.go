package conversion

import (
	"context"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"reflect"
	"testing"
)

func TestTraefikMultipleBackends(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-multiple-backends.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Input: &bundle.Metadata, NetworkPolicy: "cilium", TraefikNamespace: "synthetic-controller", TraefikPodSelector: map[string]string{"app": "synthetic-traefik"}}
	result, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	var svc *corev1.Service
	routes := map[string]routeService{}
	var policy *unstructured.Unstructured
	for _, obj := range result.Objects {
		switch obj := obj.(type) {
		case *corev1.Service:
			svc = obj
		case *ingressRoute:
			routes[obj.Name] = obj.Spec.Routes[0].Services[0]
		case *unstructured.Unstructured:
			if obj.GetName() == "traefik-library" {
				policy = obj
			}
		}
	}
	if svc == nil || len(svc.Spec.Ports) != 4 {
		t.Fatalf("wrong Service: %+v", svc)
	}
	want := map[string]routeService{
		"library-desktop-ingress":   {Name: "library", Port: 8080, Scheme: "http"},
		"library-catalog-ingress":   {Name: "library", Port: 8081, Scheme: "h2c"},
		"library-duplicate-ingress": {Name: "library", Port: 8080, Scheme: "http"},
	}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes: %#v", routes)
	}
	seen := map[string]bool{}
	for _, port := range svc.Spec.Ports {
		if seen[port.Name] || port.Port == 9999 || port.TargetPort.IntVal != port.Port {
			t.Fatalf("invalid Service ports: %+v", svc.Spec.Ports)
		}
		seen[port.Name] = true
	}
	if policy == nil {
		t.Fatal("missing ingress policy")
	}
	ingress, _, _ := unstructured.NestedSlice(policy.Object, "spec", "ingress")
	ports := ingress[0].(map[string]any)["toPorts"].([]any)[0].(map[string]any)["ports"]
	if !reflect.DeepEqual(ports, []any{map[string]any{"port": "8080", "protocol": "TCP"}, map[string]any{"port": "8081", "protocol": "TCP"}}) {
		t.Fatalf("grant widened: %#v", ports)
	}
	again, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := manifest.Encode(result.Objects)
	second, _ := manifest.Encode(again.Objects)
	if string(first) != string(second) {
		t.Fatal("nondeterministic output")
	}
}

func TestTraefikMultipleBackendsRequireSelection(t *testing.T) {
	for _, selected := range []string{"", "missing", "backend@docker"} {
		labels := baseTraefikLabels()
		labels["traefik.http.services.other.loadbalancer.server.port"] = "8080"
		if selected != "" {
			labels["traefik.http.routers.web.service"] = selected
		}
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatal("ambiguous/invalid selection accepted")
			}
		}
	}
	labels := baseTraefikLabels()
	delete(labels, "traefik.http.routers.web.rule")
	labels["traefik.http.services.other.loadbalancer.server.port"] = "8080"
	if _, err := Convert(traefikProject(labels)); err == nil {
		t.Fatal("multiple backends without routers accepted")
	}
}

func TestTraefikMultipleBackendsSamePortAndInvalidUnused(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.service"] = "BACKEND"
	labels["traefik.http.services.other.loadbalancer.server.port"] = "443"
	labels["traefik.http.services.other.loadbalancer.server.scheme"] = "http"
	labels["traefik.http.routers.other.service"] = "other"
	labels["traefik.http.routers.other.rule"] = "Host(`other.example.invalid`)"
	result, err := Convert(traefikProject(labels))
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range result.Objects {
		if svc, ok := obj.(*corev1.Service); ok && (len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Name != "http") {
			t.Fatal("shared port must be deduplicated")
		}
	}
	labels["traefik.http.services.unused.loadbalancer.server.port"] = "0"
	if result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: true}); err == nil || len(result.Objects) != 0 {
		t.Fatal("invalid unused backend silently ignored")
	}
}
