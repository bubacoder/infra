package conversion

import (
	"context"
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
)

func TestRuntimeLimitsFixtureWarningOnly(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/runtime-limits.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	service := bundle.Project.Services["worker"]
	if service.PidsLimit != 0 || len(service.Ulimits) != 0 {
		t.Fatal("omitted limits survived normalization")
	}
	for _, partial := range []bool{false, true} {
		result, err := ConvertWithOptions(bundle.Project, Options{Input: &bundle.Metadata, AllowUnsupported: partial})
		if err != nil {
			t.Fatal(err)
		}
		checkRuntimeLimitWarnings(t, result, "worker")
	}
}

func TestRuntimeLimitsDirectCallersAndInitializers(t *testing.T) {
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
			service.PidsLimit = 200
			service.Ulimits = map[string]*types.UlimitsConfig{"nofile": {Soft: 65536, Hard: 65536}, "nproc": {Single: 200}}
			project.Services[target] = service
			result, err := ConvertWithOptions(project, options)
			if err != nil {
				t.Fatal(err)
			}
			original := project.Services[target]
			if original.PidsLimit != 200 || len(original.Ulimits) != 2 {
				t.Fatal("omission changed the input")
			}
			if !reflect.DeepEqual(result.Objects, baseline.Objects) {
				t.Fatal("omission changed generated resources")
			}
			checkRuntimeLimitWarnings(t, result, target)
			again, err := ConvertWithOptions(project, options)
			if err != nil || !reflect.DeepEqual(result, again) {
				t.Fatal("omission is not deterministic")
			}
		}
	}
}

func checkRuntimeLimitWarnings(t *testing.T, result Result, service string) {
	t.Helper()
	counts := map[string]int{}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "unsupported-omitted" {
			counts[diagnostic.Path]++
		}
	}
	for _, field := range []string{"pids_limit", "ulimits"} {
		path := "services." + service + "." + field
		if counts[path] != 1 {
			t.Errorf("%s: got %d omission warnings, want one", path, counts[path])
		}
	}
}
