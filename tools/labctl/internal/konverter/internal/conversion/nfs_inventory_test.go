package conversion

import (
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestNFSInventoryConversion(t *testing.T) {
	inventory := storageinventory.Inventory{Version: 1, Server: "192.0.2.10", Clients: []string{"192.0.2.20"}, DataRoots: []string{"/srv/media"}, BackingMounts: []string{"/srv"}, Exports: map[string]storageinventory.Export{
		"books": {Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-write", Capacity: "1Gi"},
	}}
	for _, readOnly := range []bool{true, false} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/media/books", Target: "/data", ReadOnly: readOnly}}}})
		result, err := ConvertWithOptions(project, Options{NFSInventory: &inventory})
		if err != nil {
			t.Fatal(err)
		}
		var pv *corev1.PersistentVolume
		var pvc *corev1.PersistentVolumeClaim
		var deployment *appsv1.Deployment
		for _, obj := range result.Objects {
			switch obj := obj.(type) {
			case *corev1.PersistentVolume:
				pv = obj
			case *corev1.PersistentVolumeClaim:
				pvc = obj
			case *appsv1.Deployment:
				deployment = obj
			}
		}
		if pv == nil || pvc == nil || deployment == nil || pv.Spec.NFS == nil || pv.Spec.NFS.ReadOnly != readOnly || pvc.Spec.VolumeName != pv.Name || pv.Spec.ClaimRef.Name != pvc.Name {
			t.Fatal("NFS resources are missing or incorrectly bound")
		}
		pod := deployment.Spec.Template.Spec
		if pod.Volumes[0].PersistentVolumeClaim.ClaimName != pvc.Name || pod.Containers[0].VolumeMounts[0].ReadOnly != readOnly {
			t.Fatal("NFS workload reference or access mismatch")
		}
	}
}

func TestNFSInventoryFailsClosed(t *testing.T) {
	inventory := storageinventory.Inventory{Version: 1, Server: "192.0.2.10", Clients: []string{"192.0.2.20"}, DataRoots: []string{"/srv/media"}, BackingMounts: []string{"/srv"}, Exports: map[string]storageinventory.Export{
		"books": {Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-only", Capacity: "1Gi"},
	}}
	for _, source := range []string{"/srv/media/unknown", "/srv/media/books"} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: source, Target: "/data"}}}})
		result, err := ConvertWithOptions(project, Options{NFSInventory: &inventory, AllowUnsupported: true})
		if err == nil || len(result.Objects) != 0 {
			t.Fatalf("expected atomic failure for %s", source)
		}
	}
}

func TestNFSMixedModesAndLocalPaths(t *testing.T) {
	inventory := storageinventory.Inventory{Version: 1, Server: "192.0.2.10", Clients: []string{"192.0.2.20"}, DataRoots: []string{"/srv/media"}, BackingMounts: []string{"/srv"}, Exports: map[string]storageinventory.Export{
		"books": {Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-write", Capacity: "1Gi"},
	}}
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{
		{Type: "bind", Source: "/srv/media/books", Target: "/read", ReadOnly: true},
		{Type: "bind", Source: "/srv/media/books", Target: "/write"},
	}}}
	if _, err := ConvertWithOptions(projectWith(service), Options{NFSInventory: &inventory}); err == nil {
		t.Fatal("mixed access to one claim must fail")
	}
	service.Volumes = []types.ServiceVolumeConfig{{Type: "bind", Source: "/etc/localtime", Target: "/etc/localtime", ReadOnly: true}}
	result, err := ConvertWithOptions(projectWith(service), Options{NFSInventory: &inventory})
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range result.Objects {
		if d, ok := obj.(*appsv1.Deployment); ok {
			if d.Spec.Template.Spec.Volumes[0].HostPath == nil {
				t.Fatal("bind outside data roots must remain a hostPath")
			}
		}
	}
}
