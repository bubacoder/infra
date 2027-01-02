package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestPullPolicyFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/pull-policy.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]corev1.PullPolicy{"always": corev1.PullAlways, "never": corev1.PullNever, "missing": corev1.PullIfNotPresent, "latest": corev1.PullAlways, "untagged": corev1.PullAlways, "digest": corev1.PullIfNotPresent, "control": ""}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, object := range result.Objects {
			if deployment, ok := object.(*appsv1.Deployment); ok {
				seen++
				if policy := deployment.Spec.Template.Spec.Containers[0].ImagePullPolicy; policy != want[deployment.Name] {
					t.Fatalf("wrong policy for %s: %s", deployment.Name, policy)
				}
			}
		}
		if seen != len(want) {
			t.Fatal("missing policy fixture Deployments")
		}
		found := false
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Path == "services.latest.pull_policy" && strings.Contains(diagnostic.Message, "latest") {
				found = true
			}
		}
		if !found {
			t.Fatal("latest-tag exception must be diagnosed")
		}
	}
}

func TestPullPolicyMissingReferences(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		image string
		want  corev1.PullPolicy
	}{
		{"busybox", corev1.PullAlways}, {"busybox:latest", corev1.PullAlways},
		{"registry.example.invalid:5000/team/app", corev1.PullAlways},
		{"registry.example.invalid:5000/team/app:v1", corev1.PullIfNotPresent},
		{"busybox@" + digest, corev1.PullIfNotPresent},
		{"busybox:v1@" + digest, corev1.PullIfNotPresent},
		{"busybox:latest@" + digest, corev1.PullAlways},
	} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: tc.image, PullPolicy: "missing"}})
		result, err := Convert(project)
		if err != nil || result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].ImagePullPolicy != tc.want {
			t.Fatalf("reference policy mismatch: %v", err)
		}
	}
}

func TestPullPolicySafetyFailures(t *testing.T) {
	for _, policy := range []string{"build", "refresh", "daily", "weekly", "every_12h", "if_not_present", "ALWAYS", "synthetic-withheld"} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", PullPolicy: policy}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.pull_policy") || strings.Contains(err.Error(), "synthetic-withheld") {
				t.Fatalf("unsupported policy must fail atomically without values: %v", err)
			}
		}
	}
	for _, partial := range []bool{false, true} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", PullPolicy: "always", PullRefreshAfter: "1h"}})
		if result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial}); err == nil || len(result.Objects) != 0 {
			t.Fatal("refresh input must not be ignored")
		}
		for _, policy := range []string{"always", "never", "missing"} {
			project = projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "synthetic invalid image", PullPolicy: policy}})
			if result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial}); err == nil || len(result.Objects) != 0 || strings.Contains(err.Error(), "synthetic invalid image") {
				t.Fatal("unparseable reference must not cause guessed pull policy or value leakage")
			}
		}
	}
}

func TestPullPolicyInitScope(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", PullPolicy: "missing"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", PullPolicy: "never", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if pod.InitContainers[0].ImagePullPolicy != corev1.PullNever || pod.Containers[0].ImagePullPolicy != corev1.PullIfNotPresent {
		t.Fatal("initializer and consumer policies must remain independent")
	}
}
