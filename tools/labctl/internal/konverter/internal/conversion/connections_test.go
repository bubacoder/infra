package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

func TestConnectionFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/connect-client.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata, AllowUnsupported: partial}
		result, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		var policy *unstructured.Unstructured
		for _, obj := range result.Objects {
			if p, ok := obj.(*unstructured.Unstructured); ok {
				if policy != nil {
					t.Fatal("unexpected extra policy")
				}
				policy = p
			}
			if ns, ok := obj.(*corev1.Namespace); ok && ns.Name != "connect-client" {
				t.Fatal("must not create external namespace")
			}
			if _, ok := obj.(*corev1.Service); ok {
				t.Fatal("connection labels must not infer a Service")
			}
		}
		if policy == nil || policy.GetNamespace() != "connect-database" || len(validation.IsDNS1123Label(policy.GetName())) != 0 {
			t.Fatal("external namespaced policy missing")
		}
		want := map[string]any{
			"description":      "Explicit caller-owned cross-namespace ingress",
			"endpointSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "connect-database", "app.kubernetes.io/instance": "postgresql"}},
			"ingress": []any{map[string]any{
				"fromEndpoints": []any{map[string]any{"matchLabels": map[string]any{"k8s:io.kubernetes.pod.namespace": "connect-client", "k8s:app.kubernetes.io/name": "connect-client", "k8s:app.kubernetes.io/instance": "client"}}},
				"toPorts":       []any{map[string]any{"ports": []any{map[string]any{"port": "5353", "protocol": "UDP"}, map[string]any{"port": "5432", "protocol": "TCP"}}}},
			}},
		}
		if !reflect.DeepEqual(policy.Object["spec"], want) {
			t.Fatalf("policy scope differs: %#v", policy.Object["spec"])
		}
		again, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		first, _ := manifest.Encode(result.Objects)
		second, _ := manifest.Encode(again.Objects)
		if string(first) != string(second) {
			t.Fatal("nondeterministic connection output")
		}
		if strings.Contains(string(first), "konverter.connect.") {
			t.Fatal("connection instructions copied into resource metadata")
		}
		if bundle.Project.Services["client"].Labels["konverter.connect.postgresql.service"] != "connect-database/postgresql" {
			t.Fatal("input labels mutated")
		}
		found := false
		for _, d := range result.Diagnostics {
			if d.Code == "security" && strings.Contains(d.Message, "connect-database") {
				found = true
			}
		}
		if !found {
			t.Fatal("external namespace write must be diagnosed")
		}
	}
}

func connectionLabels() types.Labels {
	return types.Labels{"konverter.connect.db.service": "database/postgresql", "konverter.connect.db.ports": "5432/tcp"}
}

func TestDestinationIngressRejectsUnscopedGrants(t *testing.T) {
	for _, caller := range []map[string]string{
		nil, {"*/client": "5432/tcp"}, {"db/client": "5432/tcp"},
		{"app/*": "5432/tcp"}, {"app/": "5432/tcp"}, {"app/c/other": "5432/tcp"},
		{"app/c": "5432"}, {"app/c": "5432/udp"}, {"app/c": "5432/tcp,5433/tcp"},
	} {
		if _, err := destinationIngress("db", "postgresql", []string{"5432"}, caller); err == nil {
			t.Fatalf("unsafe caller or port accepted: %v", caller)
		}
	}
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/db:1"}})
	for _, dest := range []string{"other/worker", "db/missing", "db/worker"} {
		for _, mode := range []string{"cilium", "none"} {
			opts := Options{Namespace: "db", NetworkPolicy: mode, AllowUnsupported: true, IngressFrom: map[string]map[string]string{dest: {"app/client": "5432/tcp"}}}
			if _, err := ConvertWithOptions(project, opts); err == nil {
				t.Fatal("foreign, absent or unisolated destination accepted", dest, mode)
			}
		}
	}
}

func TestConnectionLabelsFailClosed(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"konverter.connect.db.target", "database/postgresql"},
		{"konverter.unknown", "true"},
		{"konverter.connect.db.service", ""},
		{"konverter.connect.db.service", "database"},
		{"konverter.connect.db.service", "database/*"},
		{"konverter.connect.db.service", "Bad/postgresql"},
		{"konverter.connect.db.service", "database/postgresql@provider"},
		{"konverter.connect.db.service", "database/postgresql/extra"},
		{"konverter.connect.db.service", "example/postgresql"},
		{"konverter.connect.db.ports", ""},
		{"konverter.connect.db.ports", "5432"},
		{"konverter.connect.db.ports", "0/tcp"},
		{"konverter.connect.db.ports", "65536/tcp"},
		{"konverter.connect.db.ports", "5432/sctp"},
		{"konverter.connect.db.ports", "1-65535/tcp"},
		{"konverter.connect.db.ports", "5432/tcp,"},
		{"konverter.connect.db.ports", "5432/tcp,05432/tcp"},
		{"KONVERTER.CONNECT.DB.PORTS", "5353/udp"},
	} {
		for _, partial := range []bool{false, true} {
			labels := connectionLabels()
			labels[tc.key] = tc.value
			result, err := ConvertWithOptions(traefikProject(labels), Options{NetworkPolicy: "cilium", AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("invalid labels accepted: %s", tc.key)
			}
		}
	}
	for _, missing := range []string{"service", "ports"} {
		labels := connectionLabels()
		delete(labels, "konverter.connect.db."+missing)
		if _, err := ConvertWithOptions(traefikProject(labels), Options{NetworkPolicy: "cilium"}); err == nil {
			t.Fatal("incomplete connection accepted")
		}
	}
	for _, mode := range []string{"none", "reject"} {
		if _, err := ConvertWithOptions(traefikProject(connectionLabels()), Options{NetworkPolicy: mode, AllowUnsupported: true}); err == nil {
			t.Fatal("non-Cilium connection accepted")
		}
	}
}

func TestConnectionIdentityAndPortIsolation(t *testing.T) {
	labels := connectionLabels()
	labels["konverter.connect.db.service"] = "database/db_server"
	labels["konverter.connect.db.ports"] = "5432/udp,5432/tcp"
	labels["konverter.connect.other.service"] = "database/db_server"
	labels["konverter.connect.other.ports"] = "8080/tcp"
	labels["traefik.enable"] = "true"
	labels["traefik.http.services.web.loadbalancer.server.port"] = "80"
	labels["traefik.http.routers.web.rule"] = "Host(`synthetic.example.invalid`)"
	project := traefikProject(labels)
	project.Services["another_client"] = project.Services["worker"]
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, obj := range result.Objects {
		policy, ok := obj.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		if seen[policy.GetName()] {
			t.Fatal("policy identity collision between callers/connections")
		}
		seen[policy.GetName()] = true
		selected, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "endpointSelector", "matchLabels")
		if selected["app.kubernetes.io/instance"] != kubeName("db_server") {
			t.Fatal("destination must use generated workload identity")
		}
	}
	if len(seen) != 4 {
		t.Fatal("connections missing or swallowed by Traefik")
	}
}

func TestConnectionsCannotBelongToInitializer(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}, Labels: connectionLabels()}, Restart: "no"}
	if _, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", InitServices: []string{"prepare"}}); err == nil {
		t.Fatal("initializer labels must not be silently lost")
	}
}

func TestConnectionDestinationFixtureIdentity(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/connect-database.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{NetworkPolicy: "cilium", Input: &bundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	policy := connectionPolicy("connect-client", "client", connection{id: "postgresql", namespace: "connect-database", service: "postgresql", ports: []connectionPort{{5432, "TCP"}}})
	selector, _, _ := unstructured.NestedStringMap(policy.Object, "spec", "endpointSelector", "matchLabels")
	found := false
	for _, obj := range result.Objects {
		if deployment, ok := obj.(*appsv1.Deployment); ok {
			found = true
			for key, value := range selector {
				if deployment.Spec.Template.Labels[key] != value {
					t.Fatal("destination selector differs from independently generated workload")
				}
			}
		}
	}
	if !found {
		t.Fatal("destination workload missing")
	}
}

func TestConnectionPolicyNamesAreCallerScoped(t *testing.T) {
	c := connection{id: "db", namespace: "database", service: "postgresql", ports: []connectionPort{{5432, "TCP"}}}
	first := connectionPolicy("a-b", "c", c)
	second := connectionPolicy("a", "b-c", c)
	if first.GetName() == second.GetName() {
		t.Fatal("ambiguous joined caller names collided")
	}
	long := connectionPolicy(strings.Repeat("a", 63), strings.Repeat("b", 100), c)
	if len(validation.IsDNS1123Label(long.GetName())) != 0 {
		t.Fatal("policy name is not bounded")
	}
}

func TestConnectionIndependentOfTraefikEnable(t *testing.T) {
	labels := connectionLabels()
	labels["traefik.enable"] = "false"
	result, err := ConvertWithOptions(traefikProject(labels), Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 3 {
		t.Fatal("disabled Traefik suppressed connection or inferred exposure")
	}
}
