package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestStatefulFixture(t *testing.T) {
	mapping := map[string]projectinput.SecretReference{"oauth": {Name: "existing-secret", Key: "client-secret"}}
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/stateful/compose.yaml", SecretMappings: mapping, InitServices: []string{"permissions"}, DependencyPolicy: "app-retry"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, SecretMappings: mapping, InitServices: []string{"permissions"}, DependencyPolicy: "app-retry", LoggingPolicy: "cluster", RecreateServices: []string{"database"}})
	if err != nil {
		t.Fatal(err)
	}
	deployments := map[string]*appsv1.Deployment{}
	var service *corev1.Service
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *appsv1.Deployment:
			deployments[object.Name] = object
		case *corev1.Service:
			service = object
		case *corev1.Secret:
			t.Fatal("converter must not generate secret values")
		}
	}
	if len(deployments) != 2 || deployments["permissions"] != nil {
		t.Fatal("selected one-shot service was emitted as a Deployment")
	}
	pod := deployments["database"].Spec.Template.Spec
	if deployments["database"].Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || deployments["web"].Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatal("both explicit and default strategies must be Recreate")
	}
	if len(pod.InitContainers) != 1 || pod.InitContainers[0].Args[2] != "chown -R 999:999 /data" || pod.InitContainers[0].VolumeMounts[0].Name != pod.Containers[0].VolumeMounts[0].Name {
		t.Fatal("init ordering or shared PVC reference lost")
	}
	var shm bool
	for _, v := range pod.Volumes {
		if v.EmptyDir != nil {
			shm = v.EmptyDir.Medium == corev1.StorageMediumMemory && v.EmptyDir.SizeLimit.Value() == 128*1024*1024
		}
	}
	if !shm || service == nil || service.Spec.Type != corev1.ServiceTypeClusterIP || service.Spec.Ports[0].Port != 5432 {
		t.Fatal("shared memory or internal service missing")
	}
	web := deployments["web"].Spec.Template.Spec
	if len(web.Containers[0].SecurityContext.Capabilities.Drop) != 1 || web.Volumes[0].Secret.SecretName != "existing-secret" || !web.Containers[0].VolumeMounts[0].ReadOnly || web.Containers[0].VolumeMounts[0].MountPath != "/run/secrets/oauth" {
		t.Fatal("capabilities or existing Secret reference missing")
	}
}

func TestInitializerRejectsRolloutLabel(t *testing.T) {
	mapping := map[string]projectinput.SecretReference{"oauth": {Name: "existing-secret", Key: "client-secret"}}
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/stateful/compose.yaml", SecretMappings: mapping, InitServices: []string{"permissions"}, DependencyPolicy: "app-retry"})
	if err != nil {
		t.Fatal(err)
	}
	service := bundle.Project.Services["permissions"]
	service.Labels = types.Labels{rolloutStrategyLabel: "recreate"}
	bundle.Project.Services["permissions"] = service
	_, err = ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, SecretMappings: mapping, InitServices: []string{"permissions"}, DependencyPolicy: "app-retry", LoggingPolicy: "cluster"})
	if err == nil {
		t.Fatal("initializer cannot have an independent rollout")
	}
}

func TestStatefulSafetyFailures(t *testing.T) {
	for _, service := range []types.ServiceConfig{
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", CapAdd: []string{"CHOWN DAC_OVERRIDE"}}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", CapAdd: []string{"CHOWN", "CHOWN"}}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", ShmSize: -1}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", ShmSize: 1024, Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "data", Target: "/dev/shm"}}}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"53/sctp"}}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{Expose: types.StringOrNumberList{"80", "80"}}},
		{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Logging: &types.LoggingConfig{Driver: "syslog"}}},
	} {
		if result, err := ConvertWithOptions(projectWith(service), Options{AllowUnsupported: true, LoggingPolicy: "cluster"}); err == nil || len(result.Objects) != 0 {
			t.Fatalf("unsafe or unsupported setting must fail without partial output: %v", err)
		}
	}
}

func TestSecretMappingRequiresExplicitValidReferences(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Secrets: []types.ServiceSecretConfig{{Source: "oauth"}}}})
	project.Secrets = types.Secrets{"oauth": {File: "/must-not-read"}}
	for _, mapping := range []map[string]projectinput.SecretReference{nil, {"oauth": {Name: "INVALID", Key: "value"}}, {"oauth": {Name: "valid", Key: "invalid/key"}}, {"unknown": {Name: "valid", Key: "value"}}} {
		if result, err := ConvertWithOptions(project, Options{AllowUnsupported: true, SecretMappings: mapping}); err == nil || len(result.Objects) != 0 {
			t.Fatal("invalid/unmapped secrets must not be dropped")
		}
	}
	mapping := map[string]projectinput.SecretReference{"oauth": {Name: "existing-secret", Key: "value"}}
	for _, secret := range []types.ServiceSecretConfig{{Source: "oauth", UID: "1000"}, {Source: "oauth", GID: "1000"}, {Source: "oauth", Target: "../escape"}} {
		service := project.Services["worker"]
		service.Secrets = []types.ServiceSecretConfig{secret}
		project.Services["worker"] = service
		if _, err := ConvertWithOptions(project, Options{SecretMappings: mapping}); err == nil {
			t.Fatal("unsupported ownership or traversal accepted")
		}
	}
}

func TestInitSelectionAndDependencyPolicyFailures(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}})
	for _, options := range []Options{{InitServices: []string{"missing"}}, {InitServices: []string{"worker"}}, {RecreateServices: []string{"missing"}}, {RecreateServices: []string{"worker", "worker"}}} {
		if _, err := ConvertWithOptions(project, options); err == nil {
			t.Fatal("invalid explicit selection accepted")
		}
	}
	project.Services["init"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}}}
	service := project.Services["worker"]
	service.DependsOn = types.DependsOnConfig{"init": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}
	project.Services["worker"] = service
	if _, err := Convert(project); err == nil {
		t.Fatal("nonconventional one-shot roles must not be inferred")
	}
	options := Options{InitServices: []string{"init"}}
	if _, err := ConvertWithOptions(project, options); err != nil {
		t.Fatal(err)
	}
	service.DependsOn["init"] = types.ServiceDependency{Condition: types.ServiceConditionStarted, Required: true}
	project.Services["worker"] = service
	if _, err := ConvertWithOptions(project, options); err == nil {
		t.Fatal("init completion cannot satisfy service_started semantics")
	}
	service.DependsOn["init"] = types.ServiceDependency{Condition: types.ServiceConditionHealthy, Required: true}
	project.Services["worker"] = service
	if _, err := ConvertWithOptions(project, Options{DependencyPolicy: "app-retry"}); err == nil || !strings.Contains(err.Error(), "healthcheck") {
		t.Fatal("healthy app-retry still requires a translated healthcheck")
	}
}

func TestConventionalInitializerSelection(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}})
	project.Services["worker-init"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}}}
	worker := project.Services["worker"]
	worker.DependsOn = types.DependsOnConfig{"worker-init": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}
	project.Services["worker"] = worker
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	var deployments int
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			deployments++
			if deployment.Name != "worker" || len(deployment.Spec.Template.Spec.InitContainers) != 1 {
				t.Fatal("initializer must be attached to its consumer")
			}
		}
	}
	if deployments != 1 {
		t.Fatal("initializer must not become a separate Deployment")
	}
	if _, err := ConvertWithOptions(project, Options{InitServices: []string{"worker-init"}}); err != nil {
		t.Fatalf("explicit and conventional selection should coexist: %v", err)
	}
	init := project.Services["worker-init"]
	init.Restart = "always"
	project.Services["worker-init"] = init
	if _, err := Convert(project); err == nil {
		t.Fatal("convention must not bypass initializer safety validation")
	}
	init.Restart = ""
	project.Services["worker-init"] = init
	worker.DependsOn["worker-init"] = types.ServiceDependency{Condition: types.ServiceConditionStarted, Required: true}
	project.Services["worker"] = worker
	if _, err := Convert(project); err == nil {
		t.Fatal("conventional dependency must require successful completion")
	}
}

func TestDependencyCyclesAndOptionalEdgesRejected(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}})
	project.Services["second"] = project.Services["worker"]
	first := project.Services["worker"]
	first.DependsOn = types.DependsOnConfig{"second": {Condition: types.ServiceConditionStarted, Required: true}}
	project.Services["worker"] = first
	second := project.Services["second"]
	second.DependsOn = types.DependsOnConfig{"worker": {Condition: types.ServiceConditionStarted, Required: true}}
	project.Services["second"] = second
	if _, err := ConvertWithOptions(project, Options{DependencyPolicy: "app-retry"}); err == nil {
		t.Fatal("cyclic direct-call dependency graph was accepted")
	}
	second.DependsOn = nil
	project.Services["second"] = second
	first.DependsOn["second"] = types.ServiceDependency{Condition: types.ServiceConditionStarted, Required: false}
	project.Services["worker"] = first
	if _, err := ConvertWithOptions(project, Options{DependencyPolicy: "app-retry"}); err == nil {
		t.Fatal("optional dependency semantics were silently dropped")
	}
}

func TestInitPrivateShmIsNotMergedWithConsumerShm(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", ShmSize: 1024}})
	project.Services["init"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}, ShmSize: 1024}}
	worker := project.Services["worker"]
	worker.DependsOn = types.DependsOnConfig{"init": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}
	project.Services["worker"] = worker
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"init"}})
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 2 || pod.InitContainers[0].VolumeMounts[0].Name == pod.Containers[0].VolumeMounts[0].Name {
		t.Fatal("independent per-container shm volumes were merged")
	}
	worker.Pid = "host"
	project.Services["worker"] = worker
	if _, err := ConvertWithOptions(project, Options{InitServices: []string{"init"}}); err == nil {
		t.Fatal("init was silently given consumer host PID access")
	}
}
