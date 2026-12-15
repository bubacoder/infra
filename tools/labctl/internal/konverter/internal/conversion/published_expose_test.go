package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

func TestPublishedAndExposeFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/published-and-expose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Input: &bundle.Metadata, PublishMode: "nodeport"}
	result, err := ConvertWithOptions(bundle.Project, options)
	if err != nil {
		t.Fatal(err)
	}
	services := map[string]*corev1.Service{}
	for _, object := range result.Objects {
		if service, ok := object.(*corev1.Service); ok {
			services[service.Name] = service
		}
	}
	internal, published := services["worker"], services["worker-published"]
	if len(services) != 2 || internal == nil || published == nil {
		t.Fatalf("expected separate named Services: %v", services)
	}
	if internal.Spec.Type != corev1.ServiceTypeClusterIP || published.Spec.Type != corev1.ServiceTypeNodePort {
		t.Fatal("incorrect exposure types")
	}
	if !reflect.DeepEqual(internal.Spec.Selector, published.Spec.Selector) || !reflect.DeepEqual(internal.Labels, published.Labels) || internal.Namespace != published.Namespace {
		t.Fatal("Service identities differ")
	}
	for _, service := range []*corev1.Service{internal, published} {
		if len(service.Spec.Ports) != 2 {
			t.Fatal("TCP/UDP pair lost")
		}
		for i, port := range service.Spec.Ports {
			if port.Protocol != []corev1.Protocol{corev1.ProtocolTCP, corev1.ProtocolUDP}[i] {
				t.Fatal("protocol changed")
			}
			if service == internal {
				if port.Port != 2112 || port.TargetPort.IntVal != 2112 || port.NodePort != 0 {
					t.Fatal("internal metrics were published or remapped")
				}
			} else if port.Port != 32222 || port.NodePort != 32222 || port.TargetPort.IntVal != 2222 {
				t.Fatal("published mapping changed")
			}
		}
	}
	again, err := ConvertWithOptions(bundle.Project, options)
	if err != nil || !reflect.DeepEqual(result, again) {
		t.Fatal("conversion is not deterministic")
	}
}

func combinedPortProject() *types.Project {
	return projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"2112"}, Ports: []types.ServicePortConfig{{Target: 2222, Published: "32222"}}}})
}

func TestPublishedAndExposeValidation(t *testing.T) {
	for _, invalid := range []string{"range", "host-ip", "duplicate-nodeport", "duplicate-expose", "protocol", "name-collision"} {
		t.Run(invalid, func(t *testing.T) {
			project := combinedPortProject()
			service := project.Services["worker"]
			switch invalid {
			case "range":
				service.Ports[0].Published = "2222"
			case "host-ip":
				service.Ports[0].HostIP = "127.0.0.1"
			case "duplicate-nodeport":
				project.Services["other"] = service
			case "duplicate-expose":
				service.Expose = types.StringOrNumberList{"2112", "2112/tcp"}
			case "protocol":
				service.Expose = types.StringOrNumberList{"2112/sctp"}
			case "name-collision":
				project.Services["worker-published"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"8080"}}}
			}
			project.Services["worker"] = service
			for _, partial := range []bool{false, true} {
				result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial, PublishMode: "nodeport"})
				if err == nil || len(result.Objects) != 0 {
					t.Fatal("invalid combination must fail atomically")
				}
			}
		})
	}
}

func TestPublishedAndExposeOverlappingTarget(t *testing.T) {
	project := combinedPortProject()
	service := project.Services["worker"]
	service.Expose = types.StringOrNumberList{"2222"}
	project.Services["worker"] = service
	if _, err := Convert(project); err != nil {
		t.Fatal("explicitly publishing an exposed target is valid:", err)
	}
}

func TestPublishedAndExposeAllocatedNames(t *testing.T) {
	for _, name := range []string{"1worker", strings.Repeat("a", 63), "worker_name"} {
		project := combinedPortProject()
		project.Services[name] = project.Services["worker"]
		delete(project.Services, "worker")
		result, err := Convert(project)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, object := range result.Objects {
			if service, ok := object.(*corev1.Service); ok {
				if len(service.Name) > 63 || names[service.Name] {
					t.Fatal("invalid or colliding generated Service name")
				}
				names[service.Name] = true
			}
		}
		if len(names) != 2 {
			t.Fatal("missing Services")
		}
	}
}

func TestPublishedAndExposePreservesTraefikPrecedence(t *testing.T) {
	project := traefikProject(baseTraefikLabels())
	for name, service := range project.Services {
		service.Expose = types.StringOrNumberList{"2112", "2112/udp"}
		service.Ports = []types.ServicePortConfig{{Target: 443, Published: "30443", Protocol: "tcp"}}
		project.Services[name] = service
	}
	result, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, object := range result.Objects {
		if service, ok := object.(*corev1.Service); ok {
			count++
			if service.Spec.Type != corev1.ServiceTypeClusterIP || len(service.Spec.Ports) != 3 {
				t.Fatal("Traefik/expose must share an internal Service")
			}
			for _, port := range service.Spec.Ports {
				if port.NodePort != 0 {
					t.Fatal("Traefik precedence changed")
				}
			}
		}
	}
	if count != 1 {
		t.Fatal("unexpected extra Service")
	}
	for name, service := range project.Services {
		service.Ports[0].Protocol = "udp"
		project.Services[name] = service
	}
	if result, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"}); err == nil || len(result.Objects) != 0 {
		t.Fatal("HTTP routing cannot silently drop published UDP")
	}
}
