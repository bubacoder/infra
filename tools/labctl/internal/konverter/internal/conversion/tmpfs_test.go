package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestTmpfsFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/tmpfs.yaml"})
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
			if deployment, ok := object.(*appsv1.Deployment); ok {
				pod := deployment.Spec.Template.Spec
				container := pod.Containers[0]
				if deployment.Name == "control" {
					if len(pod.Volumes) != 0 || len(container.VolumeMounts) != 0 {
						t.Fatal("absent tmpfs must not generate mounts")
					}
					continue
				}
				if len(pod.Volumes) != 2 || len(container.VolumeMounts) != 2 || pod.SecurityContext != nil || container.SecurityContext != nil || container.Resources.Limits != nil || container.Resources.Requests != nil {
					t.Fatal("tmpfs mounts lost or security/memory policy inferred")
				}
				for index, volume := range pod.Volumes {
					mount := container.VolumeMounts[index]
					if volume.EmptyDir == nil || volume.EmptyDir.Medium != corev1.StorageMediumMemory || mount.Name != volume.Name || mount.ReadOnly {
						t.Fatal("tmpfs must be writable private memory emptyDir")
					}
					if mount.MountPath == "/plain" && volume.EmptyDir.SizeLimit != nil {
						t.Fatal("plain tmpfs must not infer a size")
					}
					if mount.MountPath == "/scratch" && (volume.EmptyDir.SizeLimit == nil || volume.EmptyDir.SizeLimit.Value() != 4*1024*1024) {
						t.Fatal("binary tmpfs size lost")
					}
				}
			}
		}
		again, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		first, err := manifest.Encode(result.Objects)
		if err != nil {
			t.Fatal(err)
		}
		second, err := manifest.Encode(again.Objects)
		if err != nil || string(first) != string(second) || !reflect.DeepEqual(bundle.Project.Services["worker"].Tmpfs, types.StringList{"/plain", "/scratch:size=4m"}) {
			t.Fatal("tmpfs conversion must be deterministic and leave input unchanged")
		}
		found := false
		for _, diagnostic := range result.Diagnostics {
			if diagnostic.Path == "services.worker.tmpfs" && strings.Contains(diagnostic.Message, "container restarts") {
				found = true
			}
		}
		if !found {
			t.Fatal("restart-lifetime approximation must be diagnosed")
		}
	}
}

func TestTmpfsOptionsFailClosed(t *testing.T) {
	for _, value := range []string{"relative", "/", "/tmp/../scratch", "/scratch/", "/scratch:size=0", "/scratch:size=-1", "/scratch:size=1.5m", "/scratch:size=50%", "/scratch:size=01k", "/scratch:size=999999999999999999999g", "/scratch:size=4m,size=8m", "/scratch:mode=1777", "/scratch:uid=10001", "/scratch:gid=10002", "/scratch:noexec", "/scratch:ro", "/scratch:rw", "/scratch:", "/scratch:synthetic-withheld", "/scratch\x00hidden", "/scratch\xff", "/scratch\u0085"} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Tmpfs: types.StringList{value}}})
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.tmpfs") || strings.Contains(err.Error(), "synthetic-withheld") {
				t.Fatalf("unsupported tmpfs must fail atomically without values: %v", err)
			}
		}
	}
}

func TestTmpfsMountConflicts(t *testing.T) {
	for _, service := range []types.ServiceConfig{
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/scratch", "/scratch"}}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/scratch", "/scratch/child"}}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/scratch/child", "/scratch"}}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/dev/shm"}, ShmSize: 4096}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/scratch"}, Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "existing", Target: "/scratch/child"}}}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/scratch/child"}, Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "existing", Target: "/scratch"}}}},
		{ContainerSpec: types.ContainerSpec{Tmpfs: types.StringList{"/run"}, Secrets: []types.ServiceSecretConfig{{Source: "synthetic"}}}},
	} {
		service.Image = "busybox:1.37.0"
		for _, partial := range []bool{false, true} {
			project := projectWith(service)
			project.Secrets = types.Secrets{"synthetic": {External: true}}
			result, err := ConvertWithOptions(project, Options{AllowUnsupported: partial, SecretMappings: map[string]projectinput.SecretReference{"synthetic": {Name: "synthetic", Key: "value"}}})
			if err == nil || len(result.Objects) != 0 || !strings.Contains(err.Error(), "services.worker.tmpfs") {
				t.Fatalf("mount overlap must fail without partial output: %v", err)
			}
		}
	}
}

func TestTmpfsInitializerVolumesArePrivate(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Tmpfs: types.StringList{"/scratch:size=4m"}}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
	project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Command: types.ShellCommand{"echo", "synthetic"}, Tmpfs: types.StringList{"/scratch:size=4m"}}, Restart: "no"}
	result, err := ConvertWithOptions(project, Options{InitServices: []string{"prepare"}})
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 2 || pod.Containers[0].VolumeMounts[0].Name == pod.InitContainers[0].VolumeMounts[0].Name {
		t.Fatal("same-path tmpfs on initializer and consumer must not share storage")
	}
}

func TestTmpfsVolumeNamesDoNotOverwriteExistingVolumes(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37.0", Tmpfs: types.StringList{"/scratch"}, Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "konverter-tmpfs-0", Target: "/data"}}}})
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 2 || pod.Volumes[0].Name == pod.Volumes[1].Name || pod.Containers[0].VolumeMounts[0].Name == pod.Containers[0].VolumeMounts[1].Name {
		t.Fatal("private tmpfs allocation overwrote or reused an existing volume")
	}
}
