package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
)

func TestTraefikTransportFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-transports.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata}
	result, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{"gateway-web-ingress": "synthetic-file@file", "gateway-admin-ingress": "synthetic-crd", "gateway-plain-ingress": ""}
	found := 0
	for _, object := range result.Objects {
		if route, ok := object.(*ingressRoute); ok {
			found++
			value := objectMap(t, route)
			service := value["spec"].(map[string]any)["routes"].([]any)[0].(map[string]any)["services"].([]any)[0].(map[string]any)
			transport, present := service["serversTransport"]
			if expected[route.Name] == "" {
				if present {
					t.Fatal("transport inferred without a source label")
				}
			} else if transport != expected[route.Name] {
				t.Fatalf("transport lost or rewritten: %#v", service)
			}
			if service["scheme"] != "https" {
				t.Fatal("backend scheme changed")
			}
		}
		kind := object.GetObjectKind().GroupVersionKind().Kind
		if kind == "ServersTransport" || kind == "ConfigMap" || kind == "Secret" || kind == "HelmChartConfig" {
			t.Fatal("converter must not configure transport/controller")
		}
	}
	if found != 3 {
		t.Fatal("backend routes missing")
	}
	again, err := ConvertWithOptions(bundle.Project, options)
	if err != nil || !reflect.DeepEqual(result, again) {
		t.Fatal("transport output is not deterministic")
	}
	foundWarning := false
	for _, d := range result.Diagnostics {
		if d.Code == "external-dependency" && strings.Contains(d.Message, "transport") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatal("transport prerequisites must be diagnosed")
	}
}

func TestTraefikTransportReferencesFailClosed(t *testing.T) {
	for _, value := range []string{"", "@file", "transport@docker", "transport@kubernetescrd", "namespace/transport", "name@file@file", " name@file", "${UNRESOLVED}", "Bad Name", "Transport", "default@internal"} {
		labels := baseTraefikLabels()
		labels["traefik.http.services.backend.loadbalancer.serversTransport"] = value
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatal("invalid transport reference accepted")
			}
		}
	}
}

func TestTraefikTransportDoesNotInferHTTPSOrTLSOptions(t *testing.T) {
	for _, reference := range []string{"SyntheticTransport@file", "synthetic-crd"} {
		labels := baseTraefikLabels()
		labels["traefik.http.services.backend.loadbalancer.serversTransport"] = reference
		result, err := Convert(traefikProject(labels))
		if err != nil {
			t.Fatal(err)
		}
		for _, object := range result.Objects {
			if route, ok := object.(*ingressRoute); ok {
				backend := objectMap(t, route)["spec"].(map[string]any)["routes"].([]any)[0].(map[string]any)["services"].([]any)[0].(map[string]any)
				if backend["scheme"] != "http" || backend["serversTransport"] != reference {
					t.Fatal("transport reference changed backend protocol or reference case")
				}
				if _, exists := backend["insecureSkipVerify"]; exists {
					t.Fatal("TLS verification policy must not be generated")
				}
			}
		}
	}
}

func TestTraefikInvalidUnusedTransportFails(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.service"] = "backend"
	labels["traefik.http.services.unused.loadbalancer.server.port"] = "8080"
	labels["traefik.http.services.unused.loadbalancer.serversTransport"] = "invalid@docker"
	if result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: true}); err == nil || len(result.Objects) != 0 {
		t.Fatal("invalid unused transport must not be silently omitted")
	}
}

func TestTraefikSamePortRequiresSameScheme(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.service"] = "backend"
	labels["traefik.http.services.other.loadbalancer.server.port"] = "443"
	labels["traefik.http.services.other.loadbalancer.server.scheme"] = "https"
	labels["traefik.http.routers.other.service"] = "other"
	labels["traefik.http.routers.other.rule"] = "Host(`other.example.invalid`)"
	if result, err := Convert(traefikProject(labels)); err == nil || len(result.Objects) != 0 {
		t.Fatal("conflicting same-Service/port schemes are merged by legacy Traefik naming")
	}
}

func TestTraefikSamePortTransportConflict(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.service"] = "backend"
	labels["traefik.http.services.backend.loadbalancer.serversTransport"] = "first@file"
	labels["traefik.http.services.other.loadbalancer.server.port"] = "443"
	labels["traefik.http.services.other.loadbalancer.serversTransport"] = "second@file"
	labels["traefik.http.routers.other.service"] = "other"
	labels["traefik.http.routers.other.rule"] = "Host(`other.example.invalid`)"
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: partial})
		if err == nil || len(result.Objects) != 0 {
			t.Fatal("conflicting same-port transports accepted")
		}
	}
	labels["traefik.http.services.other.loadbalancer.serversTransport"] = "first@file"
	if _, err := Convert(traefikProject(labels)); err != nil {
		t.Fatal("same-port identical transport should work:", err)
	}
	delete(labels, "traefik.http.services.other.loadbalancer.serversTransport")
	if _, err := Convert(traefikProject(labels)); err == nil {
		t.Fatal("explicit and default transports on same port conflict")
	}
}
