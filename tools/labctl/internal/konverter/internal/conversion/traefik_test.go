package conversion

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
)

func objectMap(t *testing.T, object runtime.Object) map[string]any {
	t.Helper()
	data, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestTraefikFixture(t *testing.T) {
	project, err := compose.Load(context.Background(), compose.Options{Filename: "../../testdata/go/traefik.yaml", Environment: map[string]string{"MYDOMAIN": "example.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 7 {
		t.Fatalf("expected namespace and 2 deployment/service/route sets, got %d", len(result.Objects))
	}
	second, err := Convert(project)
	if err != nil || !reflect.DeepEqual(result, second) {
		t.Fatal("Traefik output and diagnostics must be deterministic")
	}
	for i, name := range []string{"chef", "speed"} {
		deployment := result.Objects[1+i*3].(*appsv1.Deployment)
		service := result.Objects[2+i*3].(*corev1.Service)
		route := objectMap(t, result.Objects[3+i*3])
		if service.Name != name || service.Namespace != deployment.Namespace || !reflect.DeepEqual(service.Spec.Selector, deployment.Spec.Selector.MatchLabels) || service.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Fatal("service must select the generated pods")
		}
		if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].TargetPort.IntVal != service.Spec.Ports[0].Port {
			t.Fatal("backend port must agree with service port")
		}
		if route["apiVersion"] != "traefik.io/v1alpha1" || route["kind"] != "IngressRoute" {
			t.Fatalf("unexpected CRD: %v", route)
		}
		spec := route["spec"].(map[string]any)
		if !reflect.DeepEqual(spec["entryPoints"], []any{"websecure"}) {
			t.Fatal("preserve default entrypoint")
		}
		routing := spec["routes"].([]any)[0].(map[string]any)
		host := name
		if routing["match"] != "Host(`"+host+".example.invalid`)" {
			t.Fatalf("unexpected rule %v", routing["match"])
		}
		backend := routing["services"].([]any)[0].(map[string]any)
		if backend["name"] != service.Name || backend["port"] != float64(service.Spec.Ports[0].Port) || backend["scheme"] != "http" {
			t.Fatal("route must reference generated service and preserve Docker default HTTP scheme")
		}
		middlewares := routing["middlewares"].([]any)
		if middlewares[0].(map[string]any)["name"] != map[string]string{"chef": "localaccess@file", "speed": "publicaccess@file"}[name] {
			t.Fatal("file-provider middleware reference must not be dropped or rewritten")
		}
	}
}

func traefikProject(labels types.Labels) *types.Project {
	return projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: labels}})
}

func TestRequireForwardAuth(t *testing.T) {
	labels := types.Labels{
		"traefik.enable":                                     "true",
		"traefik.http.routers.web.rule":                      "Host(`web.example.invalid`)",
		"traefik.http.routers.web.middlewares":               "localaccess-authentik@file",
		"traefik.http.services.web.loadbalancer.server.port": "8080",
	}
	trial := map[string]string{"web": "localaccess@file"}
	opts := Options{WorkloadOverrides: map[string]WorkloadOverride{"worker": {RouterMiddlewares: trial}}}
	for _, protected := range []bool{false, true} {
		want := "localaccess@file"
		if protected {
			opts.RequireForwardAuth = map[string]string{"worker": "web.example.invalid"}
			want = "localaccess-authentik@file"
		}
		result, err := ConvertWithOptions(traefikProject(labels), opts)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, obj := range result.Objects {
			if route, ok := obj.(*ingressRoute); ok {
				count++
				if route.Spec.Routes[0].Middlewares[0].Name != want || protected && route.Spec.TLS == nil {
					t.Fatal("wrong authentication boundary")
				}
			}
		}
		if count != 1 || trial["web"] != "localaccess@file" {
			t.Fatal("missing route or mutated trial input")
		}
	}
	for field, value := range map[string]string{"rule": "Host(`other.example.invalid`)", "middlewares": "localaccess@file", "priority": "100", "entrypoints": "web"} {
		key := "traefik.http.routers.web." + field
		old, present := labels[key]
		labels[key] = value
		if _, err := ConvertWithOptions(traefikProject(labels), opts); err == nil {
			t.Fatal("accepted unsafe route", field)
		}
		if present {
			labels[key] = old
		} else {
			delete(labels, key)
		}
	}
}

func TestTraefikRequiresValidBackend(t *testing.T) {
	for _, port := range []string{"", "0", "65536", "-1", "not-a-port"} {
		labels := types.Labels{"traefik.enable": "true", "traefik.http.routers.web.rule": "Host(`web.example.invalid`)"}
		if port != "" {
			labels["traefik.http.services.web.loadbalancer.server.port"] = port
		}
		if result, err := Convert(traefikProject(labels)); err == nil || len(result.Objects) != 0 {
			t.Fatalf("invalid port %q must fail without partial output", port)
		}
	}
}

func baseTraefikLabels() types.Labels {
	return types.Labels{"traefik.enable": "true", "traefik.http.routers.web.rule": "Host(`web.example.invalid`)", "traefik.http.services.backend.loadbalancer.server.port": "443"}
}

func TestTraefikUnsupportedAndInvalidLabels(t *testing.T) {
	cases := []struct{ key, value string }{
		{"traefik.enable", "yes"},
		{"traefik.http.routers.web.rule", ""},
		{"traefik.http.routers.web.rule", "Host(`web.`)"},
		{"traefik.http.routers.web.rule", "Host(``)"},
		{"traefik.http.routers.web.middlewares", "auth@docker"},
		{"traefik.http.routers.web.middlewares", "auth@kubernetescrd"},
		{"traefik.http.routers.web.middlewares", "auth@file,"},
		{"traefik.http.routers.web.middlewares", "auth,,compress"},
		{"traefik.http.routers.web.service", "other"},
		{"traefik.http.routers.web.entrypoints", ""},
		{"traefik.http.routers.web.priority", "-1"},
		{"traefik.http.routers.web.priority", "2147483648"},
		{"traefik.http.routers.web.tls", "invalid"},
		{"traefik.http.routers.web.tls.certresolver", ""},
		{"traefik.http.routers.web.tls.domains[0].main", "example.invalid"},
		{"traefik.http.services.backend.loadbalancer.server.scheme", "ftp"},
		{"traefik.http.services.backend.loadbalancer.passhostheader", "false"},
		{"traefik.http.services.second.loadbalancer.server.port", "8080"},
		{"traefik.http.middlewares.auth.basicauth.users", "placeholder"},
		{"traefik.tcp.routers.tcp.rule", "HostSNI(`*`)"},
		{"autoheal", "true"},
		{"TRAEFIK.ENABLE", "true"},
	}
	for _, tc := range cases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			labels := baseTraefikLabels()
			labels[tc.key] = tc.value
			if result, err := Convert(traefikProject(labels)); err == nil || len(result.Objects) != 0 {
				t.Fatalf("expected actionable error without partial resources: %v", result)
			}
		})
	}
}

func TestTraefikDisabledAndExplicitEnable(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.enable"] = "false"
	result, err := Convert(traefikProject(labels))
	if err != nil || len(result.Objects) != 2 {
		t.Fatalf("disabled Traefik must not generate exposure: %v", err)
	}
	delete(labels, "traefik.enable")
	if _, err := Convert(traefikProject(labels)); err == nil {
		t.Fatal("routing must require explicit enable")
	}
}

func TestTraefikDefaultRuleRequiresDomain(t *testing.T) {
	project := traefikProject(types.Labels{"traefik.enable": "true", "traefik.http.services.web.loadbalancer.server.port": "8080"})
	for _, domain := range []string{"", "${MYDOMAIN}", "bad/domain"} {
		project.Environment = types.Mapping{"MYDOMAIN": domain}
		if _, err := Convert(project); err == nil {
			t.Fatal("unresolved or invalid default rule must not produce output")
		}
	}
	project.Environment = types.Mapping{"MYDOMAIN": "example.invalid"}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	if result.Objects[3].(*ingressRoute).Spec.Routes[0].Match != "Host(`worker.example.invalid`)" {
		t.Fatal("unexpected default rule")
	}
}

func TestTraefikMultipleRoutersAndTLS(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.entrypoints"] = "websecure, other"
	labels["traefik.http.routers.web.middlewares"] = "auth@file, compress"
	labels["traefik.http.routers.web.tls"] = "true"
	labels["traefik.http.routers.web.tls.certresolver"] = "letsencrypt"
	labels["traefik.http.routers.web.priority"] = "42"
	labels["traefik.http.routers.web.service"] = "backend"
	labels["traefik.http.routers.plain.rule"] = "Host(`plain.example.invalid`) && PathPrefix(`/api`)"
	labels["traefik.http.routers.plain.entrypoints"] = "web"
	labels["traefik.http.routers.plain.tls"] = "false"
	result, err := Convert(traefikProject(labels))
	if err != nil || len(result.Objects) != 5 {
		t.Fatalf("two routers should share one Service: %v", err)
	}
	plain := result.Objects[3].(*ingressRoute)
	secure := result.Objects[4].(*ingressRoute)
	if plain.Name != "worker-plain-ingress" || plain.Spec.TLS != nil || secure.Name != "worker-web-ingress" {
		t.Fatal("unexpected router naming or TLS")
	}
	if secure.Spec.TLS == nil || secure.Spec.TLS.CertResolver != "letsencrypt" || secure.Spec.Routes[0].Priority != 42 || !reflect.DeepEqual(secure.Spec.EntryPoints, []string{"websecure", "other"}) {
		t.Fatal("TLS, priority or entrypoints lost")
	}
	if len(secure.Spec.Routes[0].Middlewares) != 2 || secure.Spec.Routes[0].Middlewares[0].Name != "auth@file" {
		t.Fatal("middleware order lost")
	}
	if secure.Spec.Routes[0].Services[0].Scheme != "http" {
		t.Fatal("port 443 must not accidentally switch Docker's HTTP backend to HTTPS")
	}
	labels["traefik.http.routers.web.tls"] = "false"
	if _, err := Convert(traefikProject(labels)); err == nil {
		t.Fatal("certresolver with explicit TLS disable must fail")
	}
}

func TestIngressRouteDeepCopy(t *testing.T) {
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.tls"] = "true"
	labels["traefik.http.routers.web.middlewares"] = "auth@file"
	result, err := Convert(traefikProject(labels))
	if err != nil {
		t.Fatal(err)
	}
	original := result.Objects[3].(*ingressRoute)
	copy := original.DeepCopyObject().(*ingressRoute)
	copy.Labels["changed"] = "true"
	copy.Spec.EntryPoints[0] = "changed"
	copy.Spec.Routes[0].Middlewares[0].Name = "changed"
	copy.Spec.Routes[0].Services[0].Name = "changed"
	copy.Spec.TLS.CertResolver = "changed"
	if original.Labels["changed"] != "" || original.Spec.EntryPoints[0] == "changed" || original.Spec.Routes[0].Middlewares[0].Name == "changed" || original.Spec.Routes[0].Services[0].Name == "changed" || original.Spec.TLS.CertResolver == "changed" {
		t.Fatal("DeepCopyObject shares mutable fields")
	}
	var nilRoute *ingressRoute
	if nilRoute.DeepCopyObject() != nil {
		t.Fatal("nil deep copy must be nil")
	}
}

func TestTraefikLongAndNumericNames(t *testing.T) {
	for _, name := range []string{"123web", "a_b", strings.Repeat("a", 100)} {
		project := traefikProject(baseTraefikLabels())
		project.Services[name] = project.Services["worker"]
		delete(project.Services, "worker")
		result, err := Convert(project)
		if err != nil {
			t.Fatal(err)
		}
		service := result.Objects[2].(*corev1.Service)
		route := result.Objects[3].(*ingressRoute)
		if len(validation.IsDNS1035Label(service.Name)) != 0 || len(validation.IsDNS1123Label(route.Name)) != 0 || route.Spec.Routes[0].Services[0].Name != service.Name {
			t.Fatal("invalid names or inconsistent references")
		}
	}
}

func TestTraefikServiceNameCollision(t *testing.T) {
	project := traefikProject(baseTraefikLabels())
	project.Services["123web"] = project.Services["worker"]
	project.Services["svc-123web"] = project.Services["worker"]
	if result, err := Convert(project); err == nil || len(result.Objects) != 0 {
		t.Fatal("Service name collision must fail atomically")
	}
}

func TestTraefikIngressRouteNameCollision(t *testing.T) {
	project := traefikProject(baseTraefikLabels())
	delete(project.Services, "worker")
	for _, name := range []string{"a", "a-b"} {
		labels := baseTraefikLabels()
		router := "c"
		if name == "a" {
			router = "b-c"
		}
		labels["traefik.http.routers."+router+".rule"] = "Host(`collision.example.invalid`)"
		project.Services[name] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: labels}}
	}
	if result, err := Convert(project); err == nil || len(result.Objects) != 0 {
		t.Fatal("ambiguous service/router concatenation must fail without output")
	}
}

func TestTraefikCaseInsensitiveLabelsAndBackendSchemes(t *testing.T) {
	for _, scheme := range []string{"https", "h2c"} {
		labels := types.Labels{
			"TRAEFIK.ENABLE":                                           "TRUE",
			"Traefik.HTTP.Routers.Web.Rule":                            "Host(\"WEB.example.invalid\", `other.example.invalid`)",
			"Traefik.HTTP.Routers.Web.Service":                         "Backend",
			"Traefik.HTTP.Routers.Web.TLS":                             "true",
			"Traefik.HTTP.Services.Backend.LoadBalancer.Server.Port":   "8080",
			"Traefik.HTTP.Services.Backend.LoadBalancer.Server.Scheme": scheme,
		}
		result, err := Convert(traefikProject(labels))
		if err != nil {
			t.Fatal(err)
		}
		route := result.Objects[3].(*ingressRoute)
		if route.Spec.TLS == nil || route.Spec.TLS.CertResolver != "" || route.Spec.Routes[0].Services[0].Scheme != scheme {
			t.Fatal("TLS enable or explicit backend scheme lost")
		}
	}
}
