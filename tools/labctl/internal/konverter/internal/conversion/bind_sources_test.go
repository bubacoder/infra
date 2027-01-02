package conversion

import (
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestBindSourceOverride(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/nginx:1"}}
	service.ContainerSpec.Volumes = []types.ServiceVolumeConfig{{
		Type: "bind", Source: "./content", Target: "/usr/share/nginx/html",
		Bind: &types.ServiceVolumeBind{CreateHostPath: true},
	}}
	overrides := map[string]WorkloadOverride{
		"worker": {BindSources: map[string]string{"/usr/share/nginx/html": "${DOCKER_VOLUMES}/dev-sites/content"}},
	}
	input := &projectinput.Metadata{Environment: map[string]types.Mapping{"worker": {"DOCKER_VOLUMES": "/srv/docker-volumes"}}}
	project := projectWith(service)
	result, err := ConvertWithOptions(project, Options{WorkloadOverrides: overrides, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if project.Services["worker"].ContainerSpec.Volumes[0].Source != "./content" {
		t.Fatal("input volume mutated")
	}
	found := false
	for _, object := range result.Objects {
		if deployment, ok := object.(*appsv1.Deployment); ok && deployment.Name == "worker" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing Deployment")
	}
	// The override must be applied to the actual converted Pod volume.
	converted, _, diagnostics, err := applyWorkloadOverrides(project, input, overrides)
	if err != nil {
		t.Fatal(err)
	}
	volume := converted.Services["worker"].ContainerSpec.Volumes[0]
	if volume.Source != "/srv/docker-volumes/dev-sites/content" || volume.Bind == nil || volume.Bind.CreateHostPath {
		t.Fatal("bind source was not replaced with an existing-directory hostPath", volume)
	}
	if len(diagnostics) != 1 {
		t.Fatal("missing bind source diagnostic", diagnostics)
	}
}

func TestBindSourceRejectsMissingOrNonBindTargets(t *testing.T) {
	base := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/nginx:1"}}
	base.ContainerSpec.Volumes = []types.ServiceVolumeConfig{
		{Type: "bind", Source: "./content", Target: "/content", Bind: &types.ServiceVolumeBind{}},
		{Type: "volume", Source: "data", Target: "/data"},
	}
	for _, override := range []map[string]string{
		{"/missing": "/srv/content"},
		{"/data": "/srv/content"},
		{"/content": "${MISSING}/content"},
		{"/content": "relative/content"},
		{"/content": "/srv/../content"},
	} {
		project := projectWith(base)
		if _, _, _, err := applyWorkloadOverrides(project, nil, map[string]WorkloadOverride{"worker": {BindSources: override}}); err == nil {
			t.Fatal("accepted invalid bind source override", override)
		}
	}
}

func TestDisableTraefikForHostNetwork(t *testing.T) {
	service := types.ServiceConfig{
		ContainerSpec: types.ContainerSpec{
			Image: "example.invalid/host:1",
			Labels: types.Labels{
				"konverter.host-network":                             "true",
				projectinput.DisableTraefikLabel:                     "true",
				"traefik.enable":                                     "true",
				"traefik.http.routers.app.rule":                      "Host(`app.example.invalid`)",
				"traefik.http.services.app.loadbalancer.server.port": "8080",
			},
		},
	}
	service.ContainerSpec.NetworkMode = "host"
	result, err := ConvertWithOptions(projectWith(service), Options{
		NetworkPolicy:      "cilium",
		TraefikNamespace:   "kube-system",
		TraefikPodSelector: map[string]string{"app.kubernetes.io/name": "traefik"},
	})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, object := range result.Objects {
		switch object := object.(type) {
		case *ingressRoute:
			t.Fatal("host-network route was not disabled")
		case *appsv1.Deployment:
			if object.Name == "worker" && object.Spec.Template.Spec.HostNetwork {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("missing host-network Deployment")
	}
}

func TestDisableHomepageDiscovery(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{
		Image: "example.invalid/nginx:1",
		Labels: types.Labels{
			projectinput.DisableHomepageDiscoveryLabel: "true",
			"traefik.enable":                                     "true",
			"traefik.http.routers.dev.rule":                      "HostRegexp(`^[a-z0-9-]+\\.dev\\.example\\.invalid$`)",
			"traefik.http.services.dev.loadbalancer.server.port": "80",
			"homepage.group":                                     "Development",
			"homepage.name":                                      "Dev Sites",
			"homepage.href":                                      "https://dev.example.invalid/",
		},
	}}
	service.Networks = map[string]*types.ServiceNetworkConfig{"proxy": {}}
	project := projectWith(service)
	project.Networks = types.Networks{"proxy": types.NetworkConfig{}}
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, object := range result.Objects {
		if route, ok := object.(*ingressRoute); ok {
			found = true
			if _, exists := route.Annotations["gethomepage.dev/enabled"]; exists {
				t.Fatal("Homepage discovery was not disabled")
			}
		}
	}
	if !found {
		t.Fatal("missing wildcard IngressRoute")
	}
}
