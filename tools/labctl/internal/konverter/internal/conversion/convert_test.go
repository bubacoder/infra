package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
)

func projectWith(service types.ServiceConfig) *types.Project {
	return &types.Project{Name: "example", Services: types.Services{"worker": service}}
}

func TestMinimalFixture(t *testing.T) {
	project, err := compose.Load(context.Background(), compose.Options{Filename: "../../testdata/go/minimal.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 2 || len(result.Diagnostics) == 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
	namespace := result.Objects[0].(*corev1.Namespace)
	deployment := result.Objects[1].(*appsv1.Deployment)
	container := deployment.Spec.Template.Spec.Containers[0]
	if namespace.Name != "minimal" || deployment.Namespace != namespace.Name || deployment.Name != "worker" || *deployment.Spec.Replicas != 1 || container.Image != "busybox:1.37" || !reflect.DeepEqual(container.Args, []string{"sleep", "3600"}) {
		t.Fatalf("unexpected generated resources: %+v %+v", namespace, deployment)
	}
	if deployment.Spec.Template.Spec.RestartPolicy != corev1.RestartPolicyAlways {
		t.Fatal("Deployments require Always")
	}
	for key, value := range deployment.Spec.Selector.MatchLabels {
		if deployment.Spec.Template.Labels[key] != value {
			t.Fatal("selector does not match pod labels")
		}
	}
}

func TestCommandsFixture(t *testing.T) {
	project, err := compose.Load(context.Background(), compose.Options{Filename: "../../testdata/go/commands.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	first := result.Objects[1].(*appsv1.Deployment)
	second := result.Objects[2].(*appsv1.Deployment)
	if first.Name != "a-worker" || second.Name != "z-worker" || second.Spec.Template.Spec.Containers[0].Name != "background-worker" {
		t.Fatal("unexpected service order or container name")
	}
}

func TestWildcardArgumentAndReadOnlyClaim(t *testing.T) {
	root := t.TempDir()
	putFile(t, root, "compose.yaml", []byte("services:\n  worker:\n    image: example.invalid/worker:1\n    command: '*.dat'\n    volumes: ['${CLAIM:?supply claim}:/data:ro']\n"))
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: root + "/compose.yaml", Environment: map[string]string{"CLAIM": "existing-data"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	container := pod.Containers[0]
	if len(container.Command) != 0 || !reflect.DeepEqual(container.Args, []string{"*.dat"}) {
		t.Fatal("wildcard must remain a literal argument to the image entrypoint")
	}
	if len(pod.Volumes) != 1 || pod.Volumes[0].PersistentVolumeClaim == nil || pod.Volumes[0].PersistentVolumeClaim.ClaimName != "existing-data" || len(container.VolumeMounts) != 1 || !container.VolumeMounts[0].ReadOnly {
		t.Fatal("interpolated read-only claim reference lost")
	}
}

func TestCommandEntrypoint(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Entrypoint: types.ShellCommand{"/bin/sh"}, Command: types.ShellCommand{"-c", "echo hello"}}}
	result, err := Convert(projectWith(service))
	if err != nil {
		t.Fatal(err)
	}
	container := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0]
	if !reflect.DeepEqual(container.Command, []string{"/bin/sh"}) || !reflect.DeepEqual(container.Args, []string{"-c", "echo hello"}) {
		t.Fatalf("wrong mapping: %+v", container)
	}
	for _, field := range []string{"empty command", "empty entrypoint", "entrypoint only"} {
		t.Run(field, func(t *testing.T) {
			service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}}
			switch field {
			case "empty command":
				service.Command = types.ShellCommand{}
			case "empty entrypoint":
				service.Entrypoint = types.ShellCommand{}
			case "entrypoint only":
				service.Entrypoint = types.ShellCommand{"/bin/sh"}
			}
			if _, err := Convert(projectWith(service)); err == nil {
				t.Fatal("must not silently inherit image defaults")
			}
		})
	}
}

func TestRestartPolicies(t *testing.T) {
	for _, policy := range []string{"", "always", "unless-stopped", "on-failure", "no", "invalid"} {
		service := types.ServiceConfig{Restart: policy, ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}}
		_, err := Convert(projectWith(service))
		wantError := policy != "" && policy != "always" && policy != "unless-stopped"
		if (err != nil) != wantError {
			t.Fatalf("restart %q: %v", policy, err)
		}
	}
}

func TestDirectCallerCannotDropFeatures(t *testing.T) {
	for _, service := range []types.ServiceConfig{
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", ReadOnly: true}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", UserNSMode: "host"}},
		{Profiles: []string{"optional"}, ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}},
		{},
	} {
		result, err := Convert(projectWith(service))
		if err == nil || len(result.Objects) != 0 {
			t.Fatalf("wanted no partial result, got %+v, %v", result, err)
		}
	}
}

func TestComposePodsDoNotReceiveKubernetesServiceLinkEnvironment(t *testing.T) {
	result, err := Convert(projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}}))
	if err != nil {
		t.Fatal(err)
	}
	links := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.EnableServiceLinks
	if links == nil || *links {
		t.Fatal("Kubernetes service-link env can override image defaults such as SEARXNG_PORT")
	}
}

func TestNamesAndDeterministicOrder(t *testing.T) {
	names := []string{"a_b", "a-b", "A-B", strings.Repeat("x", 80), strings.Repeat("x", 79) + "y"}
	project := &types.Project{Name: "example", Services: types.Services{}}
	for _, name := range names {
		project.Services[name] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}}
	}
	first, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Convert(project)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatal("conversion must be deterministic")
	}
	used := map[string]bool{}
	for _, object := range first.Objects[1:] {
		deployment := object.(*appsv1.Deployment)
		if errs := validation.IsDNS1123Label(deployment.Name); len(errs) != 0 || used[deployment.Name] {
			t.Fatalf("invalid or duplicate name: %s", deployment.Name)
		}
		used[deployment.Name] = true
	}
}

func TestNameCollisionFailsWithoutPartialObjects(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}})
	project.Services["a_b"] = project.Services["worker"]
	project.Services[kubeName("a_b")] = project.Services["worker"]
	if result, err := Convert(project); err == nil || len(result.Objects) != 0 {
		t.Fatal("a generated hash name must not collide with a valid literal service name")
	}
}

func TestDirectNetworkOptionsRejected(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}})
	project.Networks = types.Networks{"default": {Name: "example_default", Attachable: true}}
	if _, err := Convert(project); err == nil {
		t.Fatal("network options must not be silently dropped")
	}
}
