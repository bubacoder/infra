package conversion

import (
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

func TestCiliumNetworks(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Networks: map[string]*types.ServiceNetworkConfig{"proxy": nil, "backend": nil}}})
	project.Networks = types.Networks{"proxy": {Name: "proxy", External: true}, "backend": {Name: "example_backend"}, "unused": {Name: "unused"}}
	input := &projectinput.Metadata{Networks: map[string][]string{"worker": {"proxy", "backend"}}}
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium", Input: input})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Objects) != 4 {
		t.Fatalf("expected namespace, workload and two used-network policies, got %d", len(result.Objects))
	}
	labels := result.Objects[1].(*appsv1.Deployment).Spec.Template.Labels
	if labels["network.proxy"] != "true" || labels["network.backend"] != "true" {
		t.Fatal("network membership labels missing")
	}
	for _, object := range result.Objects[2:] {
		policy := object.(*unstructured.Unstructured)
		if policy.GetAPIVersion() != "cilium.io/v2" {
			t.Fatal("wrong policy API")
		}
		rules, _, _ := unstructured.NestedSlice(policy.Object, "spec", "ingress")
		peer := rules[0].(map[string]any)["fromEndpoints"].([]any)[0].(map[string]any)["matchLabels"].(map[string]any)
		if peer["k8s:io.kubernetes.pod.namespace"] != "example" {
			t.Fatal("policy must stay namespace-scoped")
		}
	}
}

func TestLongNetworkLabelsAndPolicyNames(t *testing.T) {
	first := strings.Repeat("network", 15) + "a"
	second := strings.Repeat("network", 15) + "b"
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable", Networks: map[string]*types.ServiceNetworkConfig{first: nil, second: nil}}})
	project.Networks = types.Networks{first: {Name: first, External: true}, second: {Name: second, External: true}}
	result, err := ConvertWithOptions(project, Options{NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	labels := result.Objects[1].(*appsv1.Deployment).Spec.Template.Labels
	var networkLabels int
	for key := range labels {
		if strings.HasPrefix(key, "network.") {
			networkLabels++
			if len(validation.IsQualifiedName(key)) != 0 || len(key) > 63 {
				t.Fatal("network label is not length-valid")
			}
		}
	}
	if networkLabels != 2 {
		t.Fatal("long network identities collided")
	}
	for _, object := range result.Objects[2:] {
		policy := object.(*unstructured.Unstructured)
		if len(validation.IsDNS1123Label(policy.GetName())) != 0 {
			t.Fatal("invalid bounded policy name")
		}
	}
}
