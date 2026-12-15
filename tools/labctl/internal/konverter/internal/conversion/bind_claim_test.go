package conversion

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestExplicitBindClaim(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/app/data", Target: "/data"}}}})
	opts := Options{Storage: StorageOptions{BindClaims: map[string]string{"/srv/app/data": "app-data"}}}
	result, err := ConvertWithOptions(project, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			volume := deployment.Spec.Template.Spec.Volumes[0]
			if volume.PersistentVolumeClaim == nil || volume.PersistentVolumeClaim.ClaimName != "app-data" {
				t.Fatal("explicit bind claim was not used")
			}
			return
		}
	}
	t.Fatal("missing deployment")
}

func TestExplicitBindClaimGeneration(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/app/data", Target: "/data"}}}})
	opts := Options{Storage: StorageOptions{CreateClaims: true, DefaultSize: "5Gi", StorageClass: "local-path", BindClaims: map[string]string{"/srv/app/data": "app-data"}}}
	result, err := ConvertWithOptions(project, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if claim, ok := object.(*corev1.PersistentVolumeClaim); ok && claim.Name == "app-data" {
			if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != "local-path" {
				t.Fatal("wrong claim storage class")
			}
			return
		}
	}
	t.Fatal("missing generated claim")
}

func TestUnusedBindClaimFails(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37"}})
	_, err := ConvertWithOptions(project, Options{Storage: StorageOptions{BindClaims: map[string]string{"/srv/app/data": "app-data"}}, AllowUnsupported: true})
	if err == nil {
		t.Fatal("unused mapping must fail")
	}
}

func TestExplicitBindClaimOwnership(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", User: "1000:1000", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/app/data", Target: "/data"}}}})
	opts := Options{Storage: StorageOptions{
		CreateClaims: true, DefaultSize: "5Gi", StorageClass: "local-path",
		BindClaims:     map[string]string{"/srv/app/data": "app-data"},
		OwnershipInits: []OwnershipInit{{Service: "worker", Source: "/srv/app/data", Image: "busybox:1.36@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662", UID: 1000, GID: 1000}},
	}}
	result, err := ConvertWithOptions(project, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok {
			init := deployment.Spec.Template.Spec.InitContainers
			if len(init) != 1 || init[0].SecurityContext == nil || init[0].SecurityContext.Privileged != nil && *init[0].SecurityContext.Privileged {
				t.Fatal("missing or privileged explicit ownership initializer")
			}
			if len(init[0].VolumeMounts) != 1 || init[0].VolumeMounts[0].Name != deployment.Spec.Template.Spec.Volumes[0].Name {
				t.Fatal("initializer must mount only the selected claim")
			}
			return
		}
	}
	t.Fatal("missing deployment")
}

func TestOwnershipInitializerRejectsUnsafeInputs(t *testing.T) {
	validInit := OwnershipInit{Service: "worker", Source: "/srv/app/data", Image: "busybox:1.36@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662", UID: 1000, GID: 1000}
	for _, tc := range []struct {
		name string
		edit func(*types.Project, *StorageOptions)
	}{
		{"no generated claim", func(_ *types.Project, s *StorageOptions) {
			s.CreateClaims = false
			s.DefaultSize = ""
			s.StorageClass = ""
		}},
		{"unmatched service user", func(p *types.Project, _ *StorageOptions) {
			s := p.Services["worker"]
			s.User = "999:999"
			p.Services["worker"] = s
		}},
		{"unpinned image", func(_ *types.Project, s *StorageOptions) { s.OwnershipInits[0].Image = "busybox:1.36" }},
		{"read-only bind", func(p *types.Project, _ *StorageOptions) {
			s := p.Services["worker"]
			s.Volumes[0].ReadOnly = true
			p.Services["worker"] = s
		}},
		{"shared bind", func(p *types.Project, _ *StorageOptions) { p.Services["other"] = p.Services["worker"] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", User: "1000:1000", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/app/data", Target: "/data"}}}})
			storage := StorageOptions{CreateClaims: true, DefaultSize: "5Gi", StorageClass: "local-path", BindClaims: map[string]string{"/srv/app/data": "app-data"}, OwnershipInits: []OwnershipInit{validInit}}
			tc.edit(project, &storage)
			result, err := ConvertWithOptions(project, Options{Storage: storage, AllowUnsupported: true})
			if err == nil || len(result.Objects) != 0 {
				t.Fatal("unsafe ownership configuration must fail atomically")
			}
		})
	}
}
