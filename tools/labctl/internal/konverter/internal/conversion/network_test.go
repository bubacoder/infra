package conversion

import (
	"context"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
)

func TestNetworkApproximationRequiresExplicitChoice(t *testing.T) {
	filename := "../../testdata/go/unsupported-network.yaml"
	if _, err := compose.Load(context.Background(), compose.Options{Filename: filename}); err == nil {
		t.Fatal("named networks must still fail by default")
	}
	project, err := compose.Load(context.Background(), compose.Options{Filename: filename, AllowPodNetworking: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(project); err == nil {
		t.Fatal("engine must also require explicit choice")
	}
	result, err := ConvertWithOptions(project, Options{AllowPodNetworking: true})
	if err != nil || len(result.Objects) != 2 || len(result.Diagnostics) == 0 || result.Diagnostics[0].Path != "networks" {
		t.Fatalf("expected pod-networking approximation warning: %v %+v", err, result)
	}
}

func TestNetworkApproximationCannotDropOptions(t *testing.T) {
	service := types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}}
	project := projectWith(service)
	project.Networks = types.Networks{"proxy": {Name: "proxy", Internal: true}}
	if _, err := ConvertWithOptions(project, Options{AllowPodNetworking: true}); err == nil {
		t.Fatal("internal networks cannot silently lose isolation")
	}
	project.Networks = types.Networks{"proxy": {Name: "proxy", External: true}}
	service.Networks = map[string]*types.ServiceNetworkConfig{"proxy": {Aliases: []string{"database"}}}
	project.Services["worker"] = service
	if _, err := ConvertWithOptions(project, Options{AllowPodNetworking: true}); err == nil {
		t.Fatal("DNS aliases cannot silently disappear")
	}
}
