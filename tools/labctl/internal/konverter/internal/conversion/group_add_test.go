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

func TestGroupAddFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/group-add.yaml", Environment: map[string]string{"SYNTHETIC_GID": "40001"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
		psc := pod.SecurityContext
		if psc == nil || !reflect.DeepEqual(psc.SupplementalGroups, []int64{40001, 40002}) || psc.SupplementalGroupsPolicy == nil || *psc.SupplementalGroupsPolicy != corev1.SupplementalGroupsPolicyStrict {
			t.Fatalf("explicit supplemental groups or Strict policy lost: %+v", psc)
		}
		if psc.FSGroup != nil || psc.RunAsUser != nil || psc.RunAsGroup != nil || psc.FSGroupChangePolicy != nil {
			t.Fatal("group_add must not infer ownership or Pod-wide primary identity")
		}
		container := pod.Containers[0].SecurityContext
		if container == nil || *container.RunAsUser != 10001 || *container.RunAsGroup != 10002 || container.Privileged != nil {
			t.Fatal("explicit primary identity lost or privilege inferred")
		}
		found := false
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Path == "services.worker.group_add" && strings.Contains(diagnostic.Message, "Strict") {
				found = true
			}
		}
		if !found {
			t.Fatal("Strict runtime requirement must be diagnosed")
		}
	}
}

func TestGroupAddValidation(t *testing.T) {
	for _, tc := range []struct {
		groups []string
		valid  bool
	}{
		{nil, true}, {[]string{}, true}, {[]string{"0", "40001", "4294967294", "9223372036854775807"}, true},
		{[]string{"00042"}, true}, {[]string{"named-group"}, false}, {[]string{"-1"}, false}, {[]string{"+1"}, false},
		{[]string{" 42"}, false}, {[]string{"42 "}, false}, {[]string{""}, false}, {[]string{"1.5"}, false},
		{[]string{"9223372036854775808"}, false}, {[]string{"40001", "40001"}, false}, {[]string{"42", "042"}, false},
	} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", GroupAdd: tc.groups}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if !tc.valid {
				if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.group_add") || strings.Contains(err.Error(), "named-group") {
					t.Fatalf("invalid groups must fail atomically without values: %q: %v", tc.groups, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("valid group IDs rejected: %q: %v", tc.groups, err)
			}
			psc := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.SecurityContext
			if len(tc.groups) == 0 && psc != nil {
				t.Fatal("absent/empty group_add must not change Pod security defaults")
			}
			if len(tc.groups) > 0 && (psc == nil || len(psc.SupplementalGroups) != len(tc.groups)) {
				t.Fatal("supplemental groups were omitted")
			}
		}
	}
}

func TestGroupAddRejectsInitCombinations(t *testing.T) {
	for _, target := range []string{"prepare", "worker"} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
			project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
			service := project.Services[target]
			service.GroupAdd = []string{"40001"}
			project.Services[target] = service
			result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}, AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services."+target+".group_add") || !strings.Contains(err.Error(), "init") {
				t.Fatalf("init combination must not share or discard groups (%s): %v", target, err)
			}
		}
	}
}

func TestGroupAddLeavesUnrelatedInitPodUnchanged(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}}, Restart: "no"}
	project.Services["separate"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", GroupAdd: []string{"40001"}}}
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			pod := deployment.Spec.Template.Spec
			if deployment.Name == "worker" && (pod.SecurityContext != nil || len(pod.InitContainers) != 1) {
				t.Fatal("unrelated groups changed the initializer Pod")
			}
			if deployment.Name == "separate" && (pod.SecurityContext == nil || len(pod.InitContainers) != 0) {
				t.Fatal("separate Deployment lost its groups")
			}
		}
	}
}
