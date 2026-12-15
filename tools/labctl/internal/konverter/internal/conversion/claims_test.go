package conversion

import (
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	"reflect"
	"strings"
	"testing"
)

func TestGeneratedClaims(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "z", Target: "/z"}, {Type: "volume", Source: "a", Target: "/a"}}}})
	project.Volumes = types.Volumes{"z": {}, "a": {}}
	options := Options{Storage: StorageOptions{CreateClaims: true, DefaultSize: "16Gi", StorageClass: "local-path"}}
	claims, _, err := generatedClaims(project, options, "synthetic")
	if err != nil || len(claims) != 2 || claims[0].Name != "a" || claims[1].Name != "z" {
		t.Fatalf("unordered or incorrect claims: %v %v", claims, err)
	}
	again, _, err := generatedClaims(project, options, "synthetic")
	if err != nil || !reflect.DeepEqual(claims, again) {
		t.Fatal("nondeterministic claims")
	}
	options.Input = &projectinput.Metadata{Claims: map[string]string{"a": "shared", "z": "shared"}}
	if _, _, err := generatedClaims(project, options, "synthetic"); err == nil {
		t.Fatal("claim collision accepted")
	}
	options.Input = &projectinput.Metadata{Claims: map[string]string{"a": strings.Repeat("a", 64)}}
	claims, _, err = generatedClaims(project, options, "synthetic")
	if err != nil || len(claims[0].Labels["app.kubernetes.io/instance"]) > 63 {
		t.Fatal("invalid label on long claim name")
	}
}

func TestStorageOptionsValidation(t *testing.T) {
	for _, size := range []string{"", "0", "-1Gi", "bad", "999999999999999999999999"} {
		if err := (StorageOptions{CreateClaims: true, DefaultSize: size, StorageClass: "local-path"}).Validate(); err == nil {
			t.Fatalf("invalid size accepted: %s", size)
		}
	}
}

func TestPerClaimSizesRequireEveryGeneratedClaim(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", Volumes: []types.ServiceVolumeConfig{{Type: "volume", Source: "a", Target: "/a"}, {Type: "volume", Source: "b", Target: "/b"}}}})
	project.Volumes = types.Volumes{"a": {}, "b": {}}
	options := Options{Storage: StorageOptions{CreateClaims: true, StorageClass: "local-path", ClaimSizes: map[string]string{"a": "1Gi", "b": "5Gi"}}}
	claims, _, err := generatedClaims(project, options, "synthetic")
	if err != nil || len(claims) != 2 || claims[0].Spec.Resources.Requests.Storage().String() != "1Gi" || claims[1].Spec.Resources.Requests.Storage().String() != "5Gi" {
		t.Fatalf("unexpected sizes: %v %v", claims, err)
	}
	delete(options.Storage.ClaimSizes, "b")
	if _, _, err := generatedClaims(project, options, "synthetic"); err == nil {
		t.Fatal("missing claim size accepted")
	}
	options.Storage.ClaimSizes["b"] = "5Gi"
	options.Storage.ClaimSizes["unused"] = "1Gi"
	if _, _, err := generatedClaims(project, options, "synthetic"); err == nil {
		t.Fatal("unused claim size accepted")
	}
}
