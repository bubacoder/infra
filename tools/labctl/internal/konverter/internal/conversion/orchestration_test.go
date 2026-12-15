package conversion

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

func TestConversionOrderingAndInputIsolation(t *testing.T) {
	project := &types.Project{
		Name: "example",
		Services: types.Services{
			"z-worker": {ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}},
			"a-web": {
				Restart: "unless-stopped",
				WorkloadSpec: types.WorkloadSpec{
					Expose: []string{"9090"},
					Ports:  []types.ServicePortConfig{{Target: 8080, Published: "8080"}},
				},
				ContainerSpec: types.ContainerSpec{
					Image: "example.invalid/web:1", PullPolicy: "never", Hostname: "web",
					Environment: types.MappingWithEquals{"MODE": ptrString("example")},
					Labels: types.Labels{
						"traefik.enable":                                     "true",
						"traefik.http.routers.web.rule":                      "Host(`web.example.invalid`)",
						"traefik.http.services.web.loadbalancer.server.port": "8080",
					},
				},
			},
		},
	}
	before, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	var objects []string
	for _, object := range result.Objects {
		metadata, err := meta.Accessor(object)
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, object.GetObjectKind().GroupVersionKind().Kind+"/"+metadata.GetName())
	}
	wantObjects := []string{
		"Namespace/example",
		"Deployment/a-web",
		"Service/a-web",
		"IngressRoute/a-web-ingress",
		"Service/a-web-published",
		"Deployment/z-worker",
	}
	if !reflect.DeepEqual(objects, wantObjects) {
		t.Fatalf("object order: got %v, want %v", objects, wantObjects)
	}
	var diagnostics []string
	for _, entry := range result.Diagnostics {
		diagnostics = append(diagnostics, entry.Code+"/"+entry.Path)
	}
	wantDiagnostics := []string{
		"approximation/networks.default",
		"approximation/services.a-web.pull_policy",
		"approximation/services.a-web.hostname",
		"approximation/services.a-web.restart",
		"plaintext-environment/services.a-web.environment",
		"availability/services.a-web",
		"external-dependency/services.a-web.labels",
		"approximation/services.a-web.expose",
		"external-dependency/services.a-web.ports",
		"security/services.a-web.ports",
		"availability/services.z-worker",
		"security/kubernetes.serviceAccount",
	}
	if !reflect.DeepEqual(diagnostics, wantDiagnostics) {
		t.Fatalf("diagnostic order: got %v, want %v", diagnostics, wantDiagnostics)
	}
	again, err := Convert(project)
	if err != nil || !reflect.DeepEqual(result, again) {
		t.Fatal("repeated conversion changed results")
	}
	after, err := json.Marshal(project)
	if err != nil || string(before) != string(after) {
		t.Fatal("conversion mutated input")
	}
}

func TestConversionValidationPrecedence(t *testing.T) {
	for _, test := range []struct {
		name    string
		project *types.Project
		options Options
		message string
		path    string
	}{
		{
			name: "options before project", options: Options{PublishMode: "invalid"},
			message: "unknown publish mode",
		},
		{
			name:    "image before restart",
			project: projectWith(types.ServiceConfig{Restart: "no"}),
			path:    "services.worker.image",
		},
		{
			name: "restart before security",
			project: projectWith(types.ServiceConfig{
				Restart: "no", ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", User: "invalid"},
			}),
			path: "services.worker.restart",
		},
		{
			name: "workload before exposure",
			project: projectWith(types.ServiceConfig{
				WorkloadSpec:  types.WorkloadSpec{Expose: []string{"invalid"}},
				ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", User: "invalid"},
			}),
			message: "service worker: user requires nonnegative int64 UID[:GID]; named users/groups cannot be translated",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := ConvertWithOptions(test.project, test.options)
			if err == nil || !reflect.DeepEqual(result, Result{}) {
				t.Fatal("expected error without partial result")
			}
			if test.message != "" && err.Error() != test.message {
				t.Fatalf("got %v, want %s", err, test.message)
			}
			if test.path != "" {
				entry, ok := err.(diagnostic.Diagnostic)
				if !ok || entry.Path != test.path {
					t.Fatalf("got %v, want diagnostic at %s", err, test.path)
				}
			}
		})
	}
}
