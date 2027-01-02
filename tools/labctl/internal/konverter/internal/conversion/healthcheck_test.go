package conversion

import (
	"context"
	"testing"
	"time"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func duration(value time.Duration) *types.Duration { d := types.Duration(value); return &d }

func TestHealthcheckReadiness(t *testing.T) {
	retries := uint64(3)
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{HealthCheck: &types.HealthCheckConfig{Test: types.HealthCheckTest{"CMD-SHELL", "test -f /tmp/ready && test \"$MODE\" = ok"}, Interval: duration(30 * time.Second), Timeout: duration(10 * time.Second), StartPeriod: duration(40 * time.Second), Retries: &retries}}})
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		container := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0]
		probe := container.ReadinessProbe
		if probe == nil || probe.PeriodSeconds != 30 || probe.TimeoutSeconds != 10 || probe.InitialDelaySeconds != 40 || probe.FailureThreshold != 3 || probe.Exec.Command[0] != "/bin/sh" || probe.Exec.Command[2] != "test -f /tmp/ready && test \"$MODE\" = ok" || container.LivenessProbe != nil || container.StartupProbe != nil {
			t.Fatalf("wrong healthcheck translation: %+v", container)
		}
	}
}

func TestHealthcheckLoadingFixtures(t *testing.T) {
	for _, partial := range []bool{false, true} {
		bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/healthcheck.yaml", AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		var deployment *appsv1.Deployment
		for _, object := range result.Objects {
			if d, ok := object.(*appsv1.Deployment); ok {
				deployment = d
			}
		}
		if deployment == nil || deployment.Spec.Template.Spec.Containers[0].ReadinessProbe == nil {
			t.Fatal("healthcheck was omitted or did not survive loading")
		}
		if deployment.Spec.Template.Spec.Containers[0].ReadinessProbe.InitialDelaySeconds != 1 {
			t.Fatal("loaded healthcheck initial delay lost")
		}
	}
}

func TestHealthcheckValidationAndDefaults(t *testing.T) {
	probe, err := readinessProbe("test", &types.HealthCheckConfig{Test: types.HealthCheckTest{"CMD", "true"}, Interval: duration(1500 * time.Millisecond)})
	if err != nil || probe.PeriodSeconds != 2 || probe.TimeoutSeconds != 30 || probe.FailureThreshold != 3 || probe.Exec.Command[0] != "true" {
		t.Fatalf("defaults or rounding lost: %+v %v", probe, err)
	}
	for _, health := range []*types.HealthCheckConfig{nil, {Disable: true}, {Test: types.HealthCheckTest{"NONE"}}} {
		probe, err := readinessProbe("test", health)
		if err != nil || probe != nil {
			t.Fatal("disabled checks must not introduce probes")
		}
	}
	zero := uint64(0)
	huge := uint64(1) << 32
	for _, health := range []*types.HealthCheckConfig{{}, {Test: types.HealthCheckTest{"CMD"}}, {Test: types.HealthCheckTest{"UNKNOWN", "true"}}, {Test: types.HealthCheckTest{"CMD-SHELL", "true", "extra"}}, {Test: types.HealthCheckTest{"CMD", "true"}, StartInterval: duration(time.Second)}, {Test: types.HealthCheckTest{"CMD", "true"}, Timeout: duration(-time.Second)}, {Test: types.HealthCheckTest{"CMD", "true"}, Retries: &zero}, {Test: types.HealthCheckTest{"CMD", "true"}, Retries: &huge}} {
		if _, err := readinessProbe("test", health); err == nil {
			t.Fatalf("unsupported healthcheck accepted: %+v", health)
		}
	}
}
