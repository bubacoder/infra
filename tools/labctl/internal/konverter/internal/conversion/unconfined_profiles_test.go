package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestUnconfinedProfilesFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/unconfined-profiles.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		options := Options{Input: &bundle.Metadata, AllowUnsupported: partial}
		result, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		for _, object := range result.Objects {
			deployment, ok := object.(*appsv1.Deployment)
			if !ok {
				continue
			}
			pod := deployment.Spec.Template.Spec
			if pod.SecurityContext != nil || len(deployment.Spec.Template.Annotations) != 0 {
				t.Fatal("profile must not affect Pod defaults or use legacy annotations")
			}
			sc := pod.Containers[0].SecurityContext
			if deployment.Name == "control" {
				if sc != nil {
					t.Fatal("absent profiles changed defaults")
				}
				continue
			}
			want := &corev1.SecurityContext{}
			if deployment.Name == "desktop" || deployment.Name == "combined" {
				want.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}
			}
			if deployment.Name == "backup" || deployment.Name == "combined" {
				want.AppArmorProfile = &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}
			}
			if deployment.Name == "combined" {
				allow := false
				want.AllowPrivilegeEscalation = &allow
			}
			if !reflect.DeepEqual(sc, want) {
				t.Fatalf("profile lost or extra permissions inferred: %+v", sc)
			}
		}
		warnings := 0
		for _, d := range result.Diagnostics {
			if d.Code == "security" && strings.Contains(d.Message, "Unconfined") {
				warnings++
			}
		}
		if warnings != 4 {
			t.Fatalf("expected four profile security warnings, got %d", warnings)
		}
		again, err := ConvertWithOptions(bundle.Project, options)
		if err != nil || !reflect.DeepEqual(result, again) {
			t.Fatal("nondeterministic profile conversion")
		}
	}
}

func TestUnconfinedProfileSyntaxAndScope(t *testing.T) {
	for _, profile := range []string{"seccomp", "apparmor"} {
		for _, separator := range []string{":", "="} {
			for _, target := range []string{"prepare", "worker"} {
				project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
				project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}}, Restart: "no"}
				service := project.Services[target]
				service.SecurityOpt = []string{profile + separator + "unconfined"}
				project.Services[target] = service
				result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
				if err != nil {
					t.Fatal(err)
				}
				pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
				selected, other := pod.Containers[0].SecurityContext, pod.InitContainers[0].SecurityContext
				if target == "prepare" {
					selected, other = other, selected
				}
				if selected == nil || other != nil || pod.SecurityContext != nil {
					t.Fatal("security leaked across container boundary")
				}
				if profile == "seccomp" && (selected.SeccompProfile == nil || selected.SeccompProfile.Type != corev1.SeccompProfileTypeUnconfined || selected.AppArmorProfile != nil) {
					t.Fatal("wrong seccomp translation")
				}
				if profile == "apparmor" && (selected.AppArmorProfile == nil || selected.AppArmorProfile.Type != corev1.AppArmorProfileTypeUnconfined || selected.SeccompProfile != nil) {
					t.Fatal("wrong AppArmor translation")
				}
			}
		}
	}
}

func TestUnconfinedProfilesRejectInvalid(t *testing.T) {
	for _, opts := range [][]string{
		{"seccomp"}, {"apparmor"}, {"seccomp:"}, {"apparmor="},
		{"seccomp:Unconfined"}, {"AppArmor:unconfined"}, {"seccomp: unconfined"},
		{"seccomp:runtime/default"}, {"apparmor:runtime/default"},
		{"seccomp=synthetic-profile-withheld"}, {"apparmor:synthetic-profile-withheld"},
		{"seccomp:unconfined", "seccomp=unconfined"},
		{"apparmor=unconfined", "apparmor:unconfined"},
		{"seccomp:unconfined", "no-new-privileges:true", "no-new-privileges"},
		{"seccomp:unconfined", "label:disable"},
	} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", SecurityOpt: opts}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
				t.Fatalf("invalid profile must fail closed without input values: %v", err)
			}
		}
	}
}
