package conversion

import (
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestServiceAccountTokenPolicy(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		result, err := ConvertWithOptions(projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}}), Options{AutomountServiceAccountToken: enabled})
		if err != nil {
			t.Fatal(err)
		}
		pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
		if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken != enabled || pod.ServiceAccountName != "" {
			t.Fatal("token mounting must be explicit without inferring an account or RBAC")
		}
	}
}

func TestServiceAccountTokenMountConflicts(t *testing.T) {
	for _, target := range []string{"/", "/var/run", "/run", "/var/run/secrets", "/run/secrets/kubernetes.io/serviceaccount", "/var/run/secrets/kubernetes.io/serviceaccount/token"} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "synthetic", Target: target, ReadOnly: true}}}})
			if _, err := ConvertWithOptions(project, Options{AllowUnsupported: partial}); err != nil {
				t.Fatal("disabled tokens must permit the original mount:", err)
			}
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial, AutomountServiceAccountToken: true})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "service-account") {
				t.Fatalf("opt-in must reject conflicting mounts atomically: %v", err)
			}
		}
	}
}

func TestServiceAccountInitializerConflict(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}, Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "synthetic", Target: "/var/run", ReadOnly: true}}}, Restart: "no"}
	for _, enabled := range []bool{false, true} {
		result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}, AutomountServiceAccountToken: enabled})
		if enabled {
			if err == nil || len(result.Objects) != 0 {
				t.Fatal("initializer mount conflict must not disappear when attached")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}
