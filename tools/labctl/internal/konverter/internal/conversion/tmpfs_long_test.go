package conversion

import (
	"context"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"reflect"
	"strings"
	"testing"
)

func TestLongTmpfsFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/tmpfs-long.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
		if len(pod.Volumes) != 3 || len(pod.Containers[0].VolumeMounts) != 3 {
			t.Fatal("tmpfs mounts lost")
		}
		seen := map[string]bool{}
		for _, mount := range pod.Containers[0].VolumeMounts {
			seen[mount.MountPath] = true
			for _, v := range pod.Volumes {
				if v.Name == mount.Name {
					if v.EmptyDir == nil || v.EmptyDir.Medium != corev1.StorageMediumMemory || mount.ReadOnly {
						t.Fatal("not writable memory storage")
					}
					if mount.MountPath == "/tmp/cache" && (v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.Value() != 1000000000) {
						t.Fatal("byte size changed")
					}
					if mount.MountPath == "/scratch" && v.EmptyDir.SizeLimit != nil {
						t.Fatal("unsized mount acquired a limit")
					}
				}
			}
		}
		if len(seen) != 3 || pod.SecurityContext != nil || len(pod.InitContainers) > 0 || len(pod.Containers[0].Resources.Limits) > 0 {
			t.Fatal("inferred security, initializer or resources")
		}
		found := false
		for _, d := range result.Diagnostics {
			if strings.Contains(d.Message, "container restarts") {
				found = true
			}
		}
		if !found {
			t.Fatal("missing lifetime warning")
		}
		again, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil || !reflect.DeepEqual(result, again) {
			t.Fatal("nondeterministic conversion")
		}
	}
}

func TestLongTmpfsDirectOptionsAndConflicts(t *testing.T) {
	for _, volume := range []types.ServiceVolumeConfig{
		{Type: "tmpfs", Target: "/scratch", Tmpfs: &types.ServiceVolumeTmpfs{Mode: 01777}},
		{Type: "tmpfs", Target: "/scratch", Tmpfs: &types.ServiceVolumeTmpfs{Size: -1}},
		{Type: "tmpfs", Target: "/scratch", Source: "data"},
		{Type: "tmpfs", Target: "/scratch", ReadOnly: true},
		{Type: "tmpfs", Target: "/"},
		{Type: "tmpfs", Target: "/scratch/../data"},
	} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Volumes: []types.ServiceVolumeConfig{volume}}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("unsupported long tmpfs accepted: %+v", volume)
			}
		}
	}
	for _, target := range []string{"/scratch", "/scratch/child", "/"} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Tmpfs: types.StringList{"/scratch"}, Volumes: []types.ServiceVolumeConfig{{Type: "tmpfs", Target: target}}}})
		if _, err := Convert(project); err == nil {
			t.Fatal("conflicting mounts accepted")
		}
	}
}

func TestLongTmpfsInitializerStorageIsPrivate(t *testing.T) {
	volume := types.ServiceVolumeConfig{Type: "tmpfs", Target: "/scratch", Tmpfs: &types.ServiceVolumeTmpfs{Size: 4096}}
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Volumes: []types.ServiceVolumeConfig{volume}}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"true"}, Volumes: []types.ServiceVolumeConfig{volume}}, Restart: "no"}
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 2 || pod.Containers[0].VolumeMounts[0].Name == pod.InitContainers[0].VolumeMounts[0].Name {
		t.Fatal("initializer and consumer shared tmpfs")
	}
}
