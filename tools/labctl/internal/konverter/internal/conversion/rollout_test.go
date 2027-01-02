package conversion

import (
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestDefaultRolloutIsRecreate(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}}
	result, err := Convert(projectWith(service))
	if err != nil {
		t.Fatal(err)
	}
	deployment := result.Objects[1].(*appsv1.Deployment)
	if deployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || deployment.Spec.Strategy.RollingUpdate != nil {
		t.Fatal("default rollout must explicitly use Recreate")
	}
	service.Labels = types.Labels{rolloutStrategyLabel: "recreate"}
	explicit, err := Convert(projectWith(service))
	if err != nil || !reflect.DeepEqual(result.Objects, explicit.Objects) {
		t.Fatalf("default and explicit Recreate differ: %v", err)
	}
}

func TestRecreateLabelMatchesCLIWithStatefulMount(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image: "nginx:stable",
		Volumes: []types.ServiceVolumeConfig{
			{Type: "bind", Source: "/srv/data", Target: "/data"},
		},
	}}
	withCLI, err := ConvertWithOptions(projectWith(service), Options{RecreateServices: []string{"worker"}})
	if err != nil {
		t.Fatal(err)
	}
	service.Labels = types.Labels{rolloutStrategyLabel: "recreate"}
	withLabel, err := Convert(projectWith(service))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(withCLI.Objects, withLabel.Objects) {
		t.Fatal("recreate label and CLI flag generated different resources")
	}
	if !reflect.DeepEqual(withCLI.Diagnostics, withLabel.Diagnostics) {
		t.Fatal("recreate label and CLI flag generated different diagnostics")
	}
	if _, err := ConvertWithOptions(projectWith(service), Options{RecreateServices: []string{"worker"}}); err == nil {
		t.Fatal("duplicate label and CLI selection accepted")
	}
	service.Labels[rolloutMaxSurgeLabel] = "1"
	if _, err := Convert(projectWith(service)); err == nil {
		t.Fatal("rolling parameter with recreate accepted")
	}
}

func TestRollingRolloutLabelsUseSafeDefaults(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: types.Labels{rolloutStrategyLabel: "rolling"}}}
	result, err := Convert(projectWith(service))
	if err != nil {
		t.Fatal(err)
	}
	deployment := result.Objects[1].(*appsv1.Deployment)
	if deployment.Spec.Strategy.Type != appsv1.RollingUpdateDeploymentStrategyType || deployment.Spec.Strategy.RollingUpdate.MaxSurge.IntValue() != 1 || deployment.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue() != 0 {
		t.Fatal("rolling defaults were not explicit")
	}
	if deployment.Spec.Template.Labels[rolloutStrategyLabel] != "" || len(result.Diagnostics) == 0 {
		t.Fatal("rollout label leaked or missing-healthcheck warning absent")
	}
}

func TestRolloutLabelsRejectUnsafeOrConflictingChoices(t *testing.T) {
	for _, service := range []types.ServiceConfig{
		{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: types.Labels{rolloutMaxSurgeLabel: "1"}}},
		{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: types.Labels{rolloutStrategyLabel: "rolling", rolloutMaxUnavailableLabel: "101%"}}},
		{ContainerSpec: types.ContainerSpec{
			Image:   "nginx:stable",
			Labels:  types.Labels{rolloutStrategyLabel: "rolling"},
			Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "data", Target: "/data"}},
		}},
	} {
		if _, err := Convert(projectWith(service)); err == nil {
			t.Fatal("unsafe rollout labels were accepted")
		}
	}
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Labels: types.Labels{rolloutStrategyLabel: "rolling"}}}
	if _, err := ConvertWithOptions(projectWith(service), Options{RecreateServices: []string{"worker"}}); err == nil {
		t.Fatal("CLI recreate conflict accepted")
	}
}
