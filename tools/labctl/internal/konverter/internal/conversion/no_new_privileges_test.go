package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestNoNewPrivilegesFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/no-new-privileges.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		for _, object := range result.Objects {
			if deployment, ok := object.(*appsv1.Deployment); ok {
				pod := deployment.Spec.Template.Spec
				sc := pod.Containers[0].SecurityContext
				if deployment.Name == "locked" && (sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation) {
					t.Fatal("explicit no-new-privileges was omitted")
				}
				if deployment.Name == "control" && sc != nil {
					t.Fatal("absent security_opt must not change container security defaults")
				}
				if pod.SecurityContext != nil {
					t.Fatal("container option must not infer Pod-wide security")
				}
			}
		}
	}
}

func TestNoNewPrivilegesSyntax(t *testing.T) {
	for _, option := range []string{"no-new-privileges", "no-new-privileges:true", "no-new-privileges=true"} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", SecurityOpt: []string{option}}})
		result, err := Convert(project)
		if err != nil {
			t.Fatalf("valid declaration rejected: %v", err)
		}
		sc := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].SecurityContext
		if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation || sc.Privileged != nil || sc.Capabilities != nil || sc.RunAsUser != nil || sc.RunAsGroup != nil {
			t.Fatalf("no-new-privileges lost or extra security inferred: %+v", sc)
		}
	}
}

func TestNoNewPrivilegesSafetyFailures(t *testing.T) {
	for _, service := range []types.ServiceConfig{
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:false"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges=false"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:TRUE"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:true", "no-new-privileges"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"seccomp=synthetic-profile-withheld"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:true", "apparmor=synthetic-profile-withheld"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:true"}, Privileged: true}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:true"}, CapAdd: []string{"SYS_ADMIN"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"no-new-privileges:true"}, CapAdd: []string{"ALL"}, CapDrop: []string{"SYS_ADMIN"}}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"seccomp:unconfined", "no-new-privileges:true", "apparmor:unconfined"}, Privileged: true}},
		{ContainerSpec: types.ContainerSpec{SecurityOpt: []string{"seccomp:unconfined", "no-new-privileges:true", "apparmor:unconfined"}, CapAdd: []string{"SYS_ADMIN"}}},
	} {
		service.Image = "busybox:1.37.0"
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(projectWith(service), Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
				t.Fatalf("invalid security must fail atomically without input values: %v", err)
			}
		}
	}
}

func TestNoNewPrivilegesInitScope(t *testing.T) {
	for _, target := range []string{"prepare", "worker"} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
		project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
		service := project.Services[target]
		service.SecurityOpt = []string{"no-new-privileges:true"}
		project.Services[target] = service
		result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
		if err != nil {
			t.Fatal(err)
		}
		pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
		initSC := pod.InitContainers[0].SecurityContext
		mainSC := pod.Containers[0].SecurityContext
		if target == "prepare" && (initSC == nil || initSC.AllowPrivilegeEscalation == nil || *initSC.AllowPrivilegeEscalation || mainSC != nil) {
			t.Fatal("initializer security was dropped or broadened to its consumer")
		}
		if target == "worker" && (mainSC == nil || mainSC.AllowPrivilegeEscalation == nil || *mainSC.AllowPrivilegeEscalation || initSC != nil) {
			t.Fatal("consumer security was dropped or broadened to its initializer")
		}
	}
}
