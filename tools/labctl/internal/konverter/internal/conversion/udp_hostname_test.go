package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestUDPHostnameFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/udp-hostname.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, PublishMode: "nodeport"})
	if err != nil {
		t.Fatal(err)
	}
	services := 0
	deployments := 0
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *appsv1.Deployment:
			deployments++
			if object.Spec.Template.Spec.Hostname != "synthetic-"+object.Name {
				t.Fatalf("hostname lost: %+v", object.Spec.Template.Spec)
			}
		case *corev1.Service:
			services++
			ports := object.Spec.Ports
			if len(ports) != 2 || ports[0].Protocol != corev1.ProtocolTCP || ports[1].Protocol != corev1.ProtocolUDP || ports[0].Port != ports[1].Port || ports[0].Name == ports[1].Name || ports[0].TargetPort.IntVal != 18080 || ports[1].TargetPort.IntVal != 18080 {
				t.Fatalf("protocol mapping lost: %+v", ports)
			}
			if object.Name == "published" && (object.Spec.Type != corev1.ServiceTypeNodePort || ports[0].NodePort != 31053 || ports[1].NodePort != 31053) {
				t.Fatal("published TCP/UDP mapping lost")
			}
			if object.Name == "internal" && object.Spec.Type != corev1.ServiceTypeClusterIP {
				t.Fatal("expose must stay internal")
			}
		}
	}
	if services != 2 || deployments != 2 {
		t.Fatal("missing resources")
	}
}

func TestHostnameValidation(t *testing.T) {
	for _, hostname := range []string{"", "synthetic-host", "1", strings.Repeat("a", 63), "Upper", "has.dot", "has_under", "-bad", "bad-", strings.Repeat("a", 64)} {
		for _, partial := range []bool{false, true} {
			service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Hostname: hostname}}
			result, err := ConvertWithOptions(projectWith(service), Options{AllowUnsupported: partial})
			valid := hostname == "" || hostname == "synthetic-host" || hostname == "1" || len(hostname) == 63
			if valid {
				if err != nil || result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Hostname != hostname {
					t.Fatalf("valid hostname not preserved: %q: %v", hostname, err)
				}
			} else if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.hostname") {
				t.Fatalf("invalid hostname must fail atomically: %q: %v", hostname, err)
			}
		}
	}
}

func TestUDPExposeAndTraefik(t *testing.T) {
	project := traefikProject(map[string]string{
		"traefik.enable": "true",
		"traefik.http.services.web.loadbalancer.server.port": "8080",
		"traefik.http.routers.web.rule":                      "Host(`synthetic.example.invalid`)",
	})
	for name, service := range project.Services {
		service.Expose = types.StringOrNumberList{"8080/tcp", "8080/udp"}
		project.Services[name] = service
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if service, ok := object.(*corev1.Service); ok {
			if len(service.Spec.Ports) != 2 || service.Spec.Ports[0].Protocol != corev1.ProtocolTCP || service.Spec.Ports[1].Protocol != corev1.ProtocolUDP {
				t.Fatalf("Traefik merge dropped UDP: %+v", service.Spec.Ports)
			}
			return
		}
	}
	t.Fatal("no service generated")
}

func TestNodePortProtocolCollisions(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{Ports: []types.ServicePortConfig{{Target: 53, Published: "31053", Protocol: "tcp"}}}})
	other := project.Services["worker"]
	other.Ports = []types.ServicePortConfig{{Target: 53, Published: "31053", Protocol: "udp"}}
	project.Services["other"] = other
	if _, err := Convert(project); err != nil {
		t.Fatalf("TCP/UDP can share a NodePort number: %v", err)
	}
	project.Services["duplicate"] = other
	if result, err := Convert(project); err == nil || len(result.Objects) != 0 {
		t.Fatal("duplicate UDP NodePort across services must fail atomically")
	}
}

func TestInitHostnameRejected(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Hostname: "independent", Command: types.ShellCommand{"echo", "synthetic"}}})
	for _, partial := range []bool{false, true} {
		if result, err := ConvertWithOptions(project, Options{InitServices: []string{"worker"}, AllowUnsupported: partial}); err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.hostname") {
			t.Fatalf("independent init hostname must fail: %v", err)
		}
	}
}

func TestUDPRestrictions(t *testing.T) {
	for _, expose := range []types.StringOrNumberList{{"53/sctp"}, {"53/udp", "53/udp"}, {"53", "53/tcp"}, {"0/udp"}, {"65536/udp"}} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{Expose: expose}})
		if result, err := ConvertWithOptions(project, Options{AllowUnsupported: true}); err == nil || len(result.Objects) != 0 {
			t.Fatalf("invalid expose accepted: %v", expose)
		}
	}
	project := traefikProject(map[string]string{"traefik.enable": "true", "traefik.http.services.web.loadbalancer.server.port": "8080", "traefik.http.routers.web.rule": "Host(`synthetic.example.invalid`)"})
	for name, service := range project.Services {
		service.Ports = []types.ServicePortConfig{{Target: 8080, Published: "31053", Protocol: "udp"}}
		project.Services[name] = service
	}
	if _, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"}); err == nil {
		t.Fatal("HTTP Traefik must not swallow published UDP")
	}
}
