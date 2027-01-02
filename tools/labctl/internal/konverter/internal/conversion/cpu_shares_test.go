package conversion

import (
	"context"
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestCPUSharesFixtureNoResourceInference(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/cpu-shares.yaml", NetworkPolicy: "cilium"})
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
			t.Fatal("CPU-share omission changed generated resources")
		}
		found := 0
		for _, d := range result.Diagnostics {
			if d.Code == "unsupported-omitted" && d.Path == "services.worker.cpu_shares" {
				found++
			}
		}
		if found != 1 {
			t.Fatal("CPU shares need one omission warning")
		}
		for _, object := range result.Objects {
			if d, ok := object.(*appsv1.Deployment); ok && !reflect.DeepEqual(d.Spec.Template.Spec.Containers[0].Resources, corev1.ResourceRequirements{}) {
				t.Fatal("must not infer CPU or memory resources")
			}
		}
	}
}

func TestCPUSharesDirectCallersAndInitializers(t *testing.T) {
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
			service.CPUShares = 512
			project.Services[target] = service
			result, err := ConvertWithOptions(project, options)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(result.Objects, baseline.Objects) || project.Services[target].CPUShares != 512 {
				t.Fatal("CPU-share omission changed main/init resources or input")
			}
			found := 0
			for _, d := range result.Diagnostics {
				if d.Code == "unsupported-omitted" && d.Path == "services."+target+".cpu_shares" {
					found++
				}
			}
			if found != 1 {
				t.Fatal("direct normalized callers need an omission warning")
			}
			again, err := ConvertWithOptions(project, options)
			if err != nil || !reflect.DeepEqual(result, again) {
				t.Fatal("CPU-share omission is not deterministic")
			}
		}
	}
}
