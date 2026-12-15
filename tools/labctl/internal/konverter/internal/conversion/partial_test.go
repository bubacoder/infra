package conversion

import (
	"github.com/compose-spec/compose-go/v2/types"
	"testing"
)

func TestPartialModeDoesNotMutateProjectOrDropTraefikSettings(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Environment: types.MappingWithEquals{"MODE": ptrString("example")}, Networks: map[string]*types.ServiceNetworkConfig{"default": {Aliases: []string{"alias"}}}}})
	if _, err := Convert(project); err == nil {
		t.Fatal("network aliases remain unsupported without explicit partial mode")
	}
	result, err := ConvertWithOptions(project, Options{AllowUnsupported: true, NetworkPolicy: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(project.Services["worker"].Environment) != 1 || len(project.Services["worker"].Networks["default"].Aliases) != 1 {
		t.Fatal("partial conversion mutated its input")
	}
	if len(result.Diagnostics) < 3 {
		t.Fatal("missing omission diagnostics")
	}
	labels := baseTraefikLabels()
	labels["traefik.http.routers.web.tls.options"] = "unsafe-to-drop"
	if _, err := ConvertWithOptions(traefikProject(labels), Options{AllowUnsupported: true}); err == nil {
		t.Fatal("unknown Traefik settings must always fail")
	}
}
func ptrString(value string) *string { return &value }
