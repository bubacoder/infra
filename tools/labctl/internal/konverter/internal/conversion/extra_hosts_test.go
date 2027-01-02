package conversion

import (
	"context"
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

func TestExtraHostsFixtureWarningAndUnchangedResources(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/extra-hosts.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	for _, partial := range []bool{false, true} {
		options := Options{NetworkPolicy: "cilium", Input: &bundle.Metadata, AllowUnsupported: partial}
		result, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		baselineMetadata := bundle.Metadata
		baselineMetadata.Diagnostics = nil
		options.Input = &baselineMetadata
		baseline, err := ConvertWithOptions(bundle.Project, options)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(result.Objects, baseline.Objects) {
			t.Fatal("omitted hosts changed resource generation or network grants")
		}
		warnings := 0
		for _, d := range result.Diagnostics {
			if d.Path == "services.frontend.extra_hosts" && d.Code == "unsupported-omitted" {
				warnings++
			}
		}
		if warnings != 1 {
			t.Fatal("omission must produce exactly one warning")
		}
		for _, object := range result.Objects {
			if d, ok := object.(*appsv1.Deployment); ok && len(d.Spec.Template.Spec.HostAliases) != 0 {
				t.Fatal("must not infer hostAliases")
			}
		}
	}
}

func TestExtraHostsDirectCallersAndInitializerScope(t *testing.T) {
	for _, target := range []string{"prepare", "worker"} {
		for _, partial := range []bool{false, true} {
			project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
			project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", Command: types.ShellCommand{"true"}}, Restart: "no"}
			options := Options{InitServices: []string{"prepare"}, AllowUnsupported: partial}
			baseline, err := ConvertWithOptions(project, options)
			if err != nil {
				t.Fatal(err)
			}
			service := project.Services[target]
			service.ExtraHosts = types.HostsList{"synthetic-host-withheld": []string{"host-gateway", "192.0.2.10"}}
			project.Services[target] = service
			result, err := ConvertWithOptions(project, options)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result.Objects, baseline.Objects) || !reflect.DeepEqual(project.Services[target].ExtraHosts, service.ExtraHosts) {
				t.Fatal("hosts omission mutated input or affected main/init resources")
			}
			found := 0
			for _, d := range result.Diagnostics {
				if d.Path == "services."+target+".extra_hosts" && d.Code == "unsupported-omitted" {
					found++
				}
			}
			if found != 1 {
				t.Fatal("direct callers need an explicit omission warning")
			}
			again, err := ConvertWithOptions(project, options)
			if err != nil || !reflect.DeepEqual(result, again) {
				t.Fatal("hosts omission is not deterministic")
			}
		}
	}
}
