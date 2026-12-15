package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestInlineEnvironmentPipeline(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/environment.yaml", Environment: map[string]string{"INHERITED": "explicit"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		env := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].Env
		want := map[string]string{"APP_MODE": "testing", "EMPTY": "", "ENABLED": "true", "NUMBER": "42", "LITERAL": "$$(APP_MODE)/$$HOME", "INHERITED": "explicit"}
		if len(env) != len(want) {
			t.Fatalf("environment entries lost: %v", env)
		}
		previous := ""
		for _, entry := range env {
			if entry.Name <= previous || entry.Value != want[entry.Name] || entry.ValueFrom != nil {
				t.Fatalf("incorrect deterministic literal env entry: %+v", entry)
			}
			previous = entry.Name
		}
	}
}

func TestInvalidEnvironmentDoesNotLeakValues(t *testing.T) {
	for _, environment := range []types.MappingWithEquals{{"UNRESOLVED": nil}, {"INVALID=NAME": ptrString("sensitive-marker")}} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Environment: environment}})
		for _, partial := range []bool{false, true} {
			_, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if err == nil || strings.Contains(err.Error(), "sensitive-marker") {
				t.Fatalf("expected safe env validation error: %v", err)
			}
		}
	}
}

func TestEnvironmentDoesNotMutateDirectCaller(t *testing.T) {
	value := "$(OTHER)/$$"
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Environment: types.MappingWithEquals{"VALUE": &value}}})
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	actual := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].Env[0].Value
	if actual != "$$(OTHER)/$$$$" || value != "$(OTHER)/$$" {
		t.Fatal("dollar escaping mutated input or did not preserve literals")
	}
}

func TestCommandDollarsDoNotExpandAgainstContainerEnvironment(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Entrypoint: types.ShellCommand{"/bin/echo"}, Command: types.ShellCommand{"$(MODE)", "$HOME", "$$"}, Environment: types.MappingWithEquals{"MODE": ptrString("testing")}}})
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	args := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].Args
	if strings.Join(args, "|") != "$$(MODE)|$$HOME|$$$$" {
		t.Fatalf("kubelet could expand Compose-literal command dollars: %v", args)
	}
	if project.Services["worker"].Command[0] != "$(MODE)" {
		t.Fatal("escaping mutated the input command")
	}
}
