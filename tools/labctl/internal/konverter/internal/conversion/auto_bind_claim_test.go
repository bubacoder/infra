package conversion

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

func TestAutomaticBindClaims(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image:   "example.invalid/app:1",
		Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/apps/app/data", Target: "/data"}},
	}}
	project := projectWith(service)
	options := Options{Storage: StorageOptions{CreateClaims: true, DefaultSize: "10Gi", StorageClass: "local-path", AutoBindRoots: []string{"/srv/apps"}}}
	result, err := ConvertWithOptions(project, options)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, obj := range result.Objects {
		if pvc, ok := obj.(*corev1.PersistentVolumeClaim); ok {
			found = true
			if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "local-path" {
				t.Fatal("claim does not use configured storage class")
			}
		}
	}
	if !found {
		t.Fatal("automatic bind did not generate a claim")
	}
	if len(options.Storage.BindClaims) != 0 {
		t.Fatal("conversion modified input options")
	}
	service.Volumes[0].Source = "/srv/apps-other/data"
	if _, err := ConvertWithOptions(projectWith(service), options); err == nil {
		t.Fatal("unclassified bind was accepted")
	}
}

func TestAutomaticBindClassificationPreservesExplicitAndNFS(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Volumes: []types.ServiceVolumeConfig{
		{Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true},
		{Type: "bind", Source: "/srv/apps/data", Target: "/data"},
	}}})
	storage := StorageOptions{AutoBindRoots: []string{"/srv/apps"}, BindClaims: map[string]string{"/srv/apps/data": "existing-name"}}
	got, err := autoBindClaims(project, storage, map[string]string{"/srv/media": "nfs-claim"})
	if err != nil || len(got.BindClaims) != 1 || got.BindClaims["/srv/apps/data"] != "existing-name" {
		t.Fatalf("explicit or NFS classification changed: %v", err)
	}
}
