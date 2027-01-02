package conversion

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

func TestLoadBalancerFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/loadbalancer.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(bundle.Project)
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Input: &bundle.Metadata}
	result, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	services := map[string]*corev1.Service{}
	routes := 0
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *corev1.Service:
			services[object.Name] = object
		case *ingressRoute:
			routes++
			backend := object.Spec.Routes[0].Services[0]
			if backend.Name != "mqtt" || backend.Port != 9001 || object.Spec.Routes[0].Middlewares[0].Name != "synthetic-auth@file" {
				t.Fatal("Traefik backend/middleware changed")
			}
		}
	}
	if len(services) != 4 || routes != 1 {
		t.Fatal("missing independent Services/routes")
	}
	for _, name := range []string{"dns", "mqtt"} {
		internal, public := services[name], services[name+"-published"]
		if internal == nil || public == nil || internal.Spec.Type != corev1.ServiceTypeClusterIP || public.Spec.Type != corev1.ServiceTypeLoadBalancer {
			t.Fatal("wrong Service identities/types")
		}
		if !reflect.DeepEqual(internal.Spec.Selector, public.Spec.Selector) || !reflect.DeepEqual(internal.Labels, public.Labels) {
			t.Fatal("published Service does not select the same workload")
		}
		for _, port := range public.Spec.Ports {
			if port.NodePort != 0 {
				t.Fatal("explicit NodePort inferred")
			}
			if name == "dns" && (port.Port != 53 || port.TargetPort.IntVal != 5353) {
				t.Fatal("DNS mapping rewritten")
			}
			if port.Port == 2112 || port.Port == 3000 {
				t.Fatal("expose-only port leaked")
			}
		}
	}
	if len(services["dns-published"].Spec.Ports) != 2 || services["dns-published"].Spec.Ports[1].Protocol != corev1.ProtocolUDP || len(services["mqtt-published"].Spec.Ports) != 4 {
		t.Fatal("TCP/UDP publications lost")
	}
	again, err := ConvertWithOptions(bundle.Project, options)
	after, marshalErr := json.Marshal(bundle.Project)
	if err != nil || marshalErr != nil || !reflect.DeepEqual(result, again) || string(before) != string(after) {
		t.Fatal("nondeterministic output or mutated input")
	}
}

func TestLoadBalancerPortValidation(t *testing.T) {
	for _, port := range []types.ServicePortConfig{
		{Target: 53}, {Target: 53, Published: "0"}, {Target: 53, Published: "65536"},
		{Target: 0, Published: "53"}, {Target: 65536, Published: "53"},
		{Target: 53, Published: "53-54"}, {Target: 53, Published: "53", Protocol: "sctp"},
		{Target: 53, Published: "53", HostIP: "127.0.0.1"},
		{Target: 53, Published: "53", Mode: "host"}, {Target: 53, Published: "53", AppProtocol: "http"},
	} {
		project := combinedPortProject()
		service := project.Services["worker"]
		service.Ports = []types.ServicePortConfig{port}
		project.Services["worker"] = service
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(project, Options{PublishMode: "loadbalancer", AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("invalid mapping accepted: %+v", port)
			}
		}
	}
}

func TestLoadBalancerPortBoundariesAndCollision(t *testing.T) {
	project := combinedPortProject()
	service := project.Services["worker"]
	service.Expose = nil
	service.Ports = []types.ServicePortConfig{{Target: 1, Published: "1"}, {Target: 65535, Published: "65535"}, {Target: 53, Published: "53", Protocol: "tcp"}, {Target: 53, Published: "53", Protocol: "udp"}}
	project.Services["worker"] = service
	result, err := ConvertWithOptions(project, Options{PublishMode: "loadbalancer"})
	if err != nil {
		t.Fatal(err)
	}
	public := result.Objects[2].(*corev1.Service)
	if public.Name != "worker" || len(public.Spec.Ports) != 4 || public.Spec.Type != corev1.ServiceTypeLoadBalancer {
		t.Fatal("published-only naming/mappings changed")
	}
	project.Services["other"] = service
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(project, Options{PublishMode: "loadbalancer", AllowUnsupported: partial})
		if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "duplicate published") {
			t.Fatal("duplicate public port must fail atomically")
		}
	}
}

func TestLoadBalancerNameCollisionAndInvalidMode(t *testing.T) {
	project := combinedPortProject()
	project.Services["worker-published"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"8080"}}}
	for _, mode := range []string{"loadbalancer", "wrong"} {
		result, err := ConvertWithOptions(project, Options{PublishMode: mode, AllowUnsupported: true})
		if err == nil || len(result.Objects) != 0 {
			t.Fatal("collision/invalid mode accepted")
		}
	}
}
