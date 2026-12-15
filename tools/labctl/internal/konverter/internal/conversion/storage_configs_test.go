package conversion

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func putFile(t *testing.T, root, relative string, data []byte) {
	t.Helper()
	filename := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
func convertDirectory(t *testing.T, root, content string) Result {
	t.Helper()
	putFile(t, root, "compose.yaml", []byte(content))
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: filepath.Join(root, "compose.yaml"), NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{NetworkPolicy: "cilium", Input: &bundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestStorageSourcesDeduplicatedAndPropagation(t *testing.T) {
	result := convertDirectory(t, t.TempDir(), "services:\n  worker:\n    image: busybox:1.37\n    privileged: true\n    volumes:\n      - /srv/data:/data:ro,rslave\n      - /srv/data:/also-data:rw\n      - /srv/shared:/shared:rw,rshared\n      - data:/persistent\n      - data:/persistent-again:ro\n")
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 3 || len(pod.Containers[0].VolumeMounts) != 5 {
		t.Fatalf("identical sources not deduplicated: %+v", pod.Volumes)
	}
	mounts := pod.Containers[0].VolumeMounts
	if mounts[0].Name != mounts[1].Name || mounts[3].Name != mounts[4].Name || *mounts[0].MountPropagation != corev1.MountPropagationHostToContainer || *mounts[2].MountPropagation != corev1.MountPropagationBidirectional {
		t.Fatal("mount semantics changed")
	}
	for _, volume := range pod.Volumes {
		if len(validation.IsDNS1123Label(volume.Name)) != 0 {
			t.Fatal("invalid pod-volume name")
		}
	}
}

func TestBidirectionalNeverGrantsPrivilege(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/data", Target: "/data", Bind: &types.ServiceVolumeBind{Propagation: "rshared"}}}}})
	if _, err := Convert(project); err == nil || !strings.Contains(err.Error(), "requires explicit privileged") {
		t.Fatalf("expected privilege error, got %v", err)
	}
}

func TestRecursiveConfigKeysAndBinary(t *testing.T) {
	root := t.TempDir()
	putFile(t, root, "config/app.yaml", []byte("enabled: true\n"))
	putFile(t, root, "config/sub/app.yaml", []byte("nested\n"))
	putFile(t, root, "config/__path_reserved", []byte("reserved"))
	putFile(t, root, "config/.empty", nil)
	putFile(t, root, "config/binary.bin", []byte{0xff, 0, 1})
	result := convertDirectory(t, root, "services:\n  worker:\n    image: nginx:stable\n    volumes: ['././config//:/etc/app:ro']\n")
	cm := result.Objects[1].(*corev1.ConfigMap)
	pod := result.Objects[2].(*appsv1.Deployment).Spec.Template.Spec
	if len(cm.Data) != 4 || len(cm.BinaryData) != 1 || len(pod.Containers[0].VolumeMounts) != 5 {
		t.Fatal("recursive files or binary encoding lost")
	}
	for _, mount := range pod.Containers[0].VolumeMounts {
		if _, ok := cm.Data[mount.SubPath]; !ok {
			if _, ok := cm.BinaryData[mount.SubPath]; !ok {
				t.Fatal("subPath must match encoded ConfigMap key")
			}
		}
		if strings.Contains(mount.SubPath, "/") || len(validation.IsConfigMapKey(mount.SubPath)) != 0 || !mount.ReadOnly {
			t.Fatal("invalid key or writable config")
		}
	}
	if !bytes.Equal(cm.BinaryData["binary.bin"], []byte{0xff, 0, 1}) {
		t.Fatal("binary data changed")
	}
}

func TestSharedAliasesAndCycles(t *testing.T) {
	root := t.TempDir()
	putFile(t, root, "config/real/app.yaml", []byte("shared\n"))
	for _, alias := range []string{"alias-a", "alias-b"} {
		if err := os.Symlink("real", filepath.Join(root, "config", alias)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".", filepath.Join(root, "config", "real", "cycle")); err != nil {
		t.Fatal(err)
	}
	result := convertDirectory(t, root, "services:\n  first:\n    image: nginx:stable\n    volumes: ['./config:/etc/first:ro']\n  second:\n    image: nginx:stable\n    volumes: ['./config/alias-b/app.yaml:/etc/second.yaml:ro']\n")
	var cm *corev1.ConfigMap
	counts := map[string]int{}
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *corev1.ConfigMap:
			if cm != nil {
				t.Fatal("shared aliases should share one ConfigMap")
			}
			cm = object
		case *appsv1.Deployment:
			counts[object.Name] = len(object.Spec.Template.Spec.Containers[0].VolumeMounts)
		}
	}
	if cm == nil || len(cm.Data) != 3 || counts["first"] != 3 || counts["second"] != 1 {
		t.Fatalf("independent aliases were mistaken for cycles: cm=%+v counts=%v", cm, counts)
	}
	var cycle bool
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "symlink-cycle" {
			cycle = true
		}
	}
	if !cycle {
		t.Fatal("actual symlink cycles should produce a diagnostic")
	}
}

func TestSymlinkDotDotKeepsFilesystemMeaning(t *testing.T) {
	root := t.TempDir()
	putFile(t, root, "config/app.yaml", []byte("wrong"))
	putFile(t, root, "other/app.yaml", []byte("correct"))
	if err := os.MkdirAll(filepath.Join(root, "other", "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../other/nested", filepath.Join(root, "config", "link")); err != nil {
		t.Fatal(err)
	}
	result := convertDirectory(t, root, "services:\n  worker:\n    image: nginx:stable\n    volumes: ['./config/link/../app.yaml:/app:ro']\n")
	cm := result.Objects[1].(*corev1.ConfigMap)
	for _, value := range cm.Data {
		if value != "correct" {
			t.Fatal("cleaning .. changed symlink path semantics")
		}
	}
}

func TestConfigMapLimitsIncludingSharedAliases(t *testing.T) {
	for _, shared := range []bool{false, true} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "./config", Target: "/etc"}}}})
		files := []projectinput.ConfigFile{{Identity: "one", Relative: "config/one", Key: "one", Target: "/etc/one", Content: bytes.Repeat([]byte("x"), 600*1024)}, {Identity: "two", Relative: "config/two", Key: "two", Target: "/etc/two", Content: bytes.Repeat([]byte("y"), 600*1024)}}
		input := &projectinput.Metadata{Configs: map[string][]projectinput.ConfigMount{"worker": {{VolumeIndex: 0, Files: files}}}}
		if shared {
			files[1].Identity = "one"
			project.Services["second"] = project.Services["worker"]
			input.Configs["second"] = input.Configs["worker"]
		}
		if _, err := ConvertWithOptions(project, Options{Input: input}); err == nil || !strings.Contains(err.Error(), "exceeds 1MiB") {
			t.Fatalf("size limit must apply to per-service and shared ConfigMaps: %v", err)
		}
	}
}

func TestConfigNamesStableAcrossCheckouts(t *testing.T) {
	var outputs [][]byte
	for i := 0; i < 2; i++ {
		root := t.TempDir()
		putFile(t, root, "config/a.yaml", []byte("shared"))
		putFile(t, root, "config/unique.yaml", []byte("unique"))
		result := convertDirectory(t, root, "services:\n  a-shared:\n    image: nginx:stable\n    volumes: ['./config/a.yaml:/shared:ro', './config/unique.yaml:/unique:ro']\n  second:\n    image: nginx:stable\n    volumes: ['./config/a.yaml:/shared:ro']\n")
		output, err := manifest.Encode(result.Objects)
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, output)
	}
	if !bytes.Equal(outputs[0], outputs[1]) {
		t.Fatal("filesystem checkout location leaked into resource identities")
	}
}

func TestPVCNameOverrideAndFalsePrivilege(t *testing.T) {
	result := convertDirectory(t, t.TempDir(), "services:\n  worker:\n    image: nginx:stable\n    privileged: false\n    volumes: ['data:/data']\nvolumes:\n  data:\n    external: true\n    name: existing-claim\n")
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if pod.Volumes[0].PersistentVolumeClaim.ClaimName != "existing-claim" || pod.Containers[0].SecurityContext.Privileged == nil || *pod.Containers[0].SecurityContext.Privileged {
		t.Fatal("claim override or explicit false privilege lost")
	}
}

func TestConfigKeyEncodingIsBoundedAndInjective(t *testing.T) {
	used := map[string]bool{}
	for _, key := range []string{"ordinary.yaml", "nested/file.yaml", "__path_6e65737465642f66696c652e79616d6c", "..reserved", ".", strings.Repeat("directory/", 60) + "a", strings.Repeat("directory/", 60) + "b"} {
		encoded := configKey(key)
		if len(validation.IsConfigMapKey(encoded)) != 0 || used[encoded] {
			t.Fatalf("invalid or colliding encoded key: %s", encoded)
		}
		used[encoded] = true
	}
}

func TestStorageFailsWithoutSnapshotsAndForUnsupportedSources(t *testing.T) {
	for _, volume := range []types.ServiceVolumeConfig{{Type: "bind", Source: "./config/app.yaml", Target: "/app"}, {Type: "tmpfs", Target: "/tmp", Tmpfs: &types.ServiceVolumeTmpfs{Mode: 01777}}, {Type: "volume", Source: "invalid_claim", Target: "/data"}, {Type: "bind", Source: "/srv/data", Target: "relative"}, {Type: "bind", Source: "/srv/data", Target: "/data", Bind: &types.ServiceVolumeBind{SELinux: "z"}}} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Volumes: []types.ServiceVolumeConfig{volume}}})
		if _, err := ConvertWithOptions(project, Options{AllowUnsupported: true}); err == nil {
			t.Fatalf("missing config bytes or unsupported source must fail even in partial mode: %+v", volume)
		}
	}
}

func TestNormalizedLongPortAndVolumeSyntax(t *testing.T) {
	result := convertDirectory(t, t.TempDir(), "services:\n  worker:\n    image: nginx:stable\n    ports:\n      - target: 80\n        published: 30080\n        protocol: tcp\n    volumes:\n      - type: bind\n        source: /srv/existing\n        target: /data\n        read_only: true\n        bind:\n          create_host_path: false\n          propagation: rslave\n")
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	if len(pod.Volumes) != 1 || *pod.Volumes[0].HostPath.Type != corev1.HostPathDirectory || !pod.Containers[0].VolumeMounts[0].ReadOnly || *pod.Containers[0].VolumeMounts[0].MountPropagation != corev1.MountPropagationHostToContainer {
		t.Fatal("long-form bind settings were not translated")
	}
	service := result.Objects[2].(*corev1.Service)
	if service.Spec.Type != corev1.ServiceTypeLoadBalancer || service.Spec.Ports[0].Port != 30080 || service.Spec.Ports[0].NodePort != 0 || service.Spec.Ports[0].TargetPort.IntVal != 80 {
		t.Fatal("long-form port settings were not translated")
	}
}
