package conversion

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestStopGracePeriodFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/stop-grace-period.yaml"})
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
				grace := deployment.Spec.Template.Spec.TerminationGracePeriodSeconds
				switch deployment.Name {
				case "worker":
					if grace == nil || *grace != 12 {
						t.Fatal("explicit whole-second grace period lost")
					}
				case "immediate":
					if grace == nil || *grace != 0 {
						t.Fatal("explicit zero must not become an omitted default")
					}
				case "control":
					if grace != nil {
						t.Fatal("omitted grace period must preserve Kubernetes defaults")
					}
				}
			}
		}
		found := false
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Path == "services.worker.stop_grace_period" && strings.Contains(diagnostic.Message, "Pod-wide") {
				found = true
			}
		}
		if !found {
			t.Fatal("Pod-wide approximation must be diagnosed")
		}
	}
}

func TestStopGracePeriodValidation(t *testing.T) {
	for _, duration := range []time.Duration{0, time.Second, 90 * time.Second, time.Duration((int64(1<<63-1) / int64(time.Second)) * int64(time.Second)), -time.Second, -time.Nanosecond, time.Nanosecond, 1500 * time.Millisecond} {
		for _, partial := range []bool{false, true} {
			value := types.Duration(duration)
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", StopGracePeriod: &value}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if duration < 0 || duration%time.Second != 0 {
				if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.stop_grace_period") {
					t.Fatalf("invalid grace must fail atomically: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			grace := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.TerminationGracePeriodSeconds
			if grace == nil || *grace != int64(duration/time.Second) || value != types.Duration(duration) {
				t.Fatal("grace value lost, rounded or mutated")
			}
		}
	}
}

func TestStopGracePeriodRejectsInitCombinations(t *testing.T) {
	for _, target := range []string{"prepare", "worker"} {
		for _, duration := range []types.Duration{0, types.Duration(10 * time.Second)} {
			for _, partial := range []bool{false, true} {
				project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
				project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
				service := project.Services[target]
				service.StopGracePeriod = &duration
				project.Services[target] = service
				result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}, AllowUnsupported: partial})
				if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services."+target+".stop_grace_period") || !strings.Contains(err.Error(), "init") {
					t.Fatalf("init combination must not share or discard grace: %v", err)
				}
			}
		}
	}
}

func TestStopGracePeriodDoesNotAffectUnrelatedInit(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
	grace := types.Duration(7 * time.Second)
	project.Services["separate"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", StopGracePeriod: &grace}}
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			pod := deployment.Spec.Template.Spec
			if deployment.Name == "worker" && (pod.TerminationGracePeriodSeconds != nil || len(pod.InitContainers) != 1) {
				t.Fatal("separate service changed the init Pod's grace")
			}
			if deployment.Name == "separate" && (pod.TerminationGracePeriodSeconds == nil || *pod.TerminationGracePeriodSeconds != 7) {
				t.Fatal("separate service lost its grace")
			}
		}
	}
}
