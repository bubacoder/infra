package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
)

func TestDockerNetworkLabelDoesNotChangeResources(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		for _, trust := range []bool{false, true} {
			bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-docker-network.yaml", NetworkPolicy: "cilium"})
			if err != nil {
				t.Fatal(err)
			}
			service := bundle.Project.Services["editor"]
			if multiple {
				bundle.Project.Networks["private"] = types.NetworkConfig{}
				service.Networks["private"] = &types.ServiceNetworkConfig{}
				bundle.Metadata.Networks["editor"] = append(bundle.Metadata.Networks["editor"], "private")
			}
			delete(service.Labels, "traefik.docker.network")
			bundle.Project.Services["editor"] = service
			options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata}
			if trust {
				options.TraefikNamespace = "synthetic-controller"
				options.TraefikPodSelector = map[string]string{"app": "synthetic-traefik"}
			}
			baseline, err := ConvertWithOptions(bundle.Project, options)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"traefik.docker.network", "TRAEFIK.DOCKER.NETWORK"} {
				service.Labels[key] = "synthetic-docker-only-network"
				result, err := ConvertWithOptions(bundle.Project, options)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(baseline.Objects, result.Objects) {
					t.Fatal("Docker network label changed routing, Services or Cilium grants")
				}
				found := 0
				for _, d := range result.Diagnostics {
					if d.Code == "untranslated-metadata" && d.Path == "services.editor.labels."+key {
						found++
						if strings.Contains(d.Message, service.Labels[key]) {
							t.Fatal("diagnostic leaked label value")
						}
					}
				}
				if found != 1 {
					t.Fatal("expected one explicit omission diagnostic")
				}
				again, err := ConvertWithOptions(bundle.Project, options)
				if err != nil || !reflect.DeepEqual(result, again) {
					t.Fatal("conversion is not deterministic")
				}
				delete(service.Labels, key)
			}
		}
	}
}

func TestDockerNetworkLabelDoesNotEnableRouting(t *testing.T) {
	for _, labels := range []types.Labels{
		{"traefik.docker.network": "proxy"},
		{"traefik.docker.network": "proxy", "traefik.enable": "false"},
	} {
		result, err := Convert(traefikProject(labels))
		if err != nil || len(result.Objects) != 2 {
			t.Fatalf("provider label must not infer routing or isolation: %v", err)
		}
	}
}

func TestDockerNetworkLabelKeepsTraefikValidation(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, key := range []string{"TRAEFIK.DOCKER.NETWORK", "traefik.docker.network.other", "traefik.docker.lbswarm", "traefik.http.middlewares.auth.basicauth.users"} {
			labels := baseTraefikLabels()
			labels["traefik.docker.network"] = "proxy"
			labels[key] = "synthetic"
			result, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("duplicate or unknown label %s must fail atomically", key)
			}
		}
		labels := baseTraefikLabels()
		labels["traefik.docker.network"] = "proxy"
		delete(labels, "traefik.enable")
		if _, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: partial}); err == nil {
			t.Fatal("network label must not bypass explicit routing enable")
		}
	}
}
