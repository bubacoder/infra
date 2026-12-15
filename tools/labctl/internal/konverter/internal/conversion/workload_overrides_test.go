package conversion

import (
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
)

func TestExplicitWorkloadOverridesAreIsolated(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image: "busybox:1.37",
		Volumes: []types.ServiceVolumeConfig{
			{Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true},
			{Type: "bind", Source: "/srv/family", Target: "/family-media", ReadOnly: true},
		},
		Labels: types.Labels{"traefik.http.routers.worker.middlewares": "publicaccess@file"},
	}, WorkloadSpec: types.WorkloadSpec{Ports: []types.ServicePortConfig{{Target: 8096, Published: "8096", Protocol: "tcp"}}}}
	project := projectWith(service)
	original := project.Services["worker"]
	overrides := map[string]WorkloadOverride{"worker": {
		OmitReadOnlyMounts: []string{"/family-media"}, OmitPublishedPorts: true,
		RouterMiddlewares: map[string]string{"worker": "localaccess@file"},
	}}
	adjusted, _, diagnostics, err := applyWorkloadOverrides(project, nil, overrides)
	if err != nil {
		t.Fatal(err)
	}
	changed := adjusted.Services["worker"]
	if len(changed.Volumes) != 1 || changed.Volumes[0].Target != "/media" || len(changed.Ports) != 0 || changed.Labels["traefik.http.routers.worker.middlewares"] != "localaccess@file" || len(diagnostics) != 3 {
		t.Fatal("explicit workload override was not applied")
	}
	if !reflect.DeepEqual(project.Services["worker"], original) {
		t.Fatal("original Compose project was mutated")
	}
}

func TestMountOmissionReindexesConfigSnapshots(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{
		{Type: "bind", Source: "/srv/private", Target: "/private", ReadOnly: true},
		{Type: "bind", Source: "./config/app", Target: "/etc/app", ReadOnly: true},
	}}})
	input := &projectinput.Metadata{Configs: map[string][]projectinput.ConfigMount{"worker": {{VolumeIndex: 1}}}}
	_, adjusted, _, err := applyWorkloadOverrides(project, input, map[string]WorkloadOverride{"worker": {OmitReadOnlyMounts: []string{"/private"}}})
	if err != nil {
		t.Fatal(err)
	}
	if adjusted.Configs["worker"][0].VolumeIndex != 0 || input.Configs["worker"][0].VolumeIndex != 1 {
		t.Fatal("configuration snapshots were not isolated and reindexed")
	}
}

func TestWorkloadOverridesRejectUnsafeOrMissingSelections(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/data", Target: "/data"}}}})
	for _, override := range []WorkloadOverride{
		{OmitReadOnlyMounts: []string{"/missing"}},
		{OmitReadOnlyMounts: []string{"/data"}},
		{OmitWritableMounts: []string{"/data", "/data"}},
		{OmitReadOnlyMounts: []string{"/data"}, OmitWritableMounts: []string{"/data"}},
		{OmitWritableMounts: []string{"/missing"}},
		{OmitPublishedPorts: true},
		{RouterMiddlewares: map[string]string{"missing": "localaccess@file"}},
	} {
		if _, _, _, err := applyWorkloadOverrides(project, nil, map[string]WorkloadOverride{"worker": override}); err == nil {
			t.Fatal("unsafe or missing explicit selection must fail")
		}
	}
}

func TestExplicitWritableBindOmission(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{
		{Type: "bind", Source: "/srv/webdav", Target: "/data"},
		{Type: "bind", Source: "/srv/repo", Target: "/data/Infra"},
	}}})
	original := project.Services["worker"]
	adjusted, _, diagnostics, err := applyWorkloadOverrides(project, nil, map[string]WorkloadOverride{
		"worker": {OmitWritableMounts: []string{"/data/Infra"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(adjusted.Services["worker"].Volumes) != 1 || adjusted.Services["worker"].Volumes[0].Target != "/data" ||
		len(diagnostics) != 1 || !reflect.DeepEqual(project.Services["worker"], original) {
		t.Fatal("writable bind omission was not isolated to the selected target")
	}
	for _, invalid := range []types.ServiceVolumeConfig{
		{Type: "volume", Source: "repo", Target: "/data/Infra"},
		{Type: "bind", Source: "./repo", Target: "/data/Infra"},
		{Type: "bind", Source: "/srv/repo", Target: "/data/Infra", ReadOnly: true},
	} {
		test := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{invalid}}})
		if _, _, _, err := applyWorkloadOverrides(test, nil, map[string]WorkloadOverride{"worker": {OmitWritableMounts: []string{"/data/Infra"}}}); err == nil {
			t.Fatal("invalid writable omission was accepted")
		}
	}
}
