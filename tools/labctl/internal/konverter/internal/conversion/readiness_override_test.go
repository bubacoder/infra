package conversion

import (
	"strings"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestExplicitReadinessCommand(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/worker:1"}})
	options := Options{WorkloadOverrides: map[string]WorkloadOverride{
		"worker": {ReadinessCommand: []string{"python", "-c", "print('ready')"}},
	}}
	result, err := ConvertWithOptions(project, options)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			probe := deployment.Spec.Template.Spec.Containers[0].ReadinessProbe
			if probe == nil || probe.Exec == nil || len(probe.Exec.Command) != 3 || probe.TimeoutSeconds != 5 {
				t.Fatal("explicit readiness command not emitted")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("missing Deployment")
	}
	for _, command := range [][]string{{}, {""}, {strings.Repeat("x", 8193)}, {"bad\x00argument"}} {
		options.WorkloadOverrides["worker"] = WorkloadOverride{ReadinessCommand: command}
		if _, err := ConvertWithOptions(project, options); err == nil {
			t.Fatal("invalid readiness command accepted")
		}
	}
	service := project.Services["worker"]
	service.HealthCheck = &types.HealthCheckConfig{Test: types.HealthCheckTest{"CMD", "true"}}
	project.Services["worker"] = service
	options.WorkloadOverrides["worker"] = WorkloadOverride{ReadinessCommand: []string{"true"}}
	if _, err := ConvertWithOptions(project, options); err == nil {
		t.Fatal("replaced an existing Compose healthcheck")
	}
}

func TestReadinessCommandReplacesOnlyInheritedHealthcheck(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/database:1"}}
	service.HealthCheck = &types.HealthCheckConfig{}
	project := projectWith(service)
	options := Options{WorkloadOverrides: map[string]WorkloadOverride{
		"worker": {ReadinessCommand: []string{"/usr/local/bin/healthcheck.sh"}},
	}}
	if _, err := ConvertWithOptions(project, Options{}); err == nil {
		t.Fatal("inherited healthcheck must not be inferred")
	}
	result, err := ConvertWithOptions(project, options)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			probe := deployment.Spec.Template.Spec.Containers[0].ReadinessProbe
			found = probe != nil && probe.Exec != nil && len(probe.Exec.Command) == 1 && probe.Exec.Command[0] == "/usr/local/bin/healthcheck.sh"
		}
	}
	if !found {
		t.Fatal("explicit replacement readiness probe missing")
	}
	found = false
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "explicit-omission" && diagnostic.Path == "services.worker.healthcheck" {
			found = true
		}
	}
	if !found {
		t.Fatal("inherited healthcheck omission not diagnosed")
	}
	duration := types.Duration(time.Second)
	service.HealthCheck.Interval = &duration
	project.Services["worker"] = service
	if _, err := ConvertWithOptions(project, options); err == nil {
		t.Fatal("healthcheck with explicit timing must not be silently replaced")
	}
}
