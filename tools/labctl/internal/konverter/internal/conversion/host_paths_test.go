package conversion

import (
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestHostPathException(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image: "example.invalid/wg:1",
		Volumes: []types.ServiceVolumeConfig{
			{Type: "bind", Source: "/srv/apps/wg", Target: "/etc/wireguard"},
			{Type: "bind", Source: "/lib/modules", Target: "/lib/modules", ReadOnly: true},
		},
	}}
	options := Options{Storage: StorageOptions{
		CreateClaims: true, DefaultSize: "1Gi", StorageClass: "local-path",
		AutoBindRoots: []string{"/srv/apps"}, HostPaths: []string{"/lib/modules"},
	}}
	result, err := ConvertWithOptions(projectWith(service), options)
	if err != nil {
		t.Fatal(err)
	}
	var dataClaim string
	for _, obj := range result.Objects {
		if pvc, ok := obj.(*corev1.PersistentVolumeClaim); ok {
			dataClaim = pvc.Name
		}
	}
	for _, obj := range result.Objects {
		deployment, ok := obj.(*appsv1.Deployment)
		if !ok {
			continue
		}
		volumes := map[string]corev1.Volume{}
		for _, volume := range deployment.Spec.Template.Spec.Volumes {
			volumes[volume.Name] = volume
		}
		if volumes["host-modules"].HostPath == nil || volumes["host-modules"].HostPath.Path != "/lib/modules" {
			t.Fatal("kernel modules did not remain a hostPath")
		}
		if dataClaim == "" {
			t.Fatal("data bind did not generate a claim")
		}
		found := false
		for _, volume := range deployment.Spec.Template.Spec.Volumes {
			if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == dataClaim {
				found = true
			}
		}
		if !found {
			t.Fatal("data bind was not mapped to its claim")
		}
	}
}

func TestHostPathsValidation(t *testing.T) {
	for _, options := range []StorageOptions{
		{CreateClaims: true, DefaultSize: "1Gi", StorageClass: "local-path", HostPaths: []string{"relative"}},
		{CreateClaims: true, DefaultSize: "1Gi", StorageClass: "local-path", HostPaths: []string{"/lib/modules", "/lib/modules"}},
		{CreateClaims: true, DefaultSize: "1Gi", StorageClass: "local-path", HostPaths: []string{"/"}},
		{CreateClaims: true, DefaultSize: "1Gi", StorageClass: "local-path", HostPaths: []string{"/lib/modules"}, BindClaims: map[string]string{"/lib/modules": "modules"}},
	} {
		if err := options.Validate(); err == nil {
			t.Fatal("invalid hostPaths accepted", options.HostPaths)
		}
	}
}

func TestHostPathOverridesNFSMapping(t *testing.T) {
	inventory := storageinventory.Inventory{
		Version: 1, Server: "192.0.2.10", Clients: []string{"192.0.2.20"},
		DataRoots: []string{"/srv/media"}, BackingMounts: []string{"/srv"},
		Exports: map[string]storageinventory.Export{
			"books": {Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-write", Capacity: "1Gi"},
		},
	}
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image:   "example.invalid/app:1",
		Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/media/books", Target: "/data"}},
	}}
	result, err := ConvertWithOptions(projectWith(service), Options{
		NFSInventory: &inventory,
		Storage:      StorageOptions{HostPaths: []string{"/srv/media/books"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *corev1.PersistentVolume:
			t.Fatal("hostPath override was still mapped to NFS")
		case *appsv1.Deployment:
			volume := object.Spec.Template.Spec.Volumes[0]
			if volume.HostPath == nil || volume.HostPath.Path != "/srv/media/books" {
				t.Fatal("expected explicit hostPath", volume)
			}
		}
	}
}
