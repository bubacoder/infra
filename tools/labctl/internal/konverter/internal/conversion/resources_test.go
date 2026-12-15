package conversion

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func resourceString(s string) *string { return &s }

func TestServiceResourcePlanning(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/test:1"}})
	valid := ServiceResources{
		Requests: ResourceValues{CPU: resourceString("100m"), Memory: resourceString("512Mi")},
		Limits:   ResourceValues{Memory: resourceString("2Gi")},
	}
	result, err := ConvertWithOptions(project, Options{Resources: map[string]ServiceResources{"worker": valid}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, obj := range result.Objects {
		if d, ok := obj.(*appsv1.Deployment); ok {
			found = true
			r := d.Spec.Template.Spec.Containers[0].Resources
			_, cpuLimit := r.Limits[corev1.ResourceCPU]
			if r.Requests.Cpu().String() != "100m" || r.Requests.Memory().String() != "512Mi" || r.Limits.Memory().String() != "2Gi" || cpuLimit {
				t.Fatalf("unexpected resources: %#v", r)
			}
		}
	}
	if !found {
		t.Fatal("missing Deployment")
	}
	for _, tc := range []struct {
		name    string
		entries map[string]ServiceResources
	}{
		{"unknown", map[string]ServiceResources{"missing": valid}},
		{"empty", map[string]ServiceResources{"worker": {}}},
		{"invalid", map[string]ServiceResources{"worker": {Limits: ResourceValues{Memory: resourceString("invalid")}}}},
		{"zero", map[string]ServiceResources{"worker": {Limits: ResourceValues{Memory: resourceString("0")}}}},
		{"negative", map[string]ServiceResources{"worker": {Requests: ResourceValues{CPU: resourceString("-1")}}}},
		{"exceeded", map[string]ServiceResources{"worker": {Requests: ResourceValues{Memory: resourceString("3Gi")}, Limits: ResourceValues{Memory: resourceString("2Gi")}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ConvertWithOptions(project, Options{Resources: tc.entries}); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestResourceMergePreservesDevices(t *testing.T) {
	key := corev1.ResourceName("example.com/device")
	dst := corev1.ResourceRequirements{Requests: corev1.ResourceList{key: resource.MustParse("1")}, Limits: corev1.ResourceList{key: resource.MustParse("1")}}
	src := corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")}}
	mergeResources(&dst, src)
	request, limit := dst.Requests[key], dst.Limits[key]
	if request.String() != "1" || limit.String() != "1" || dst.Requests.Memory().String() != "512Mi" {
		t.Fatalf("device lost during merge: %#v", dst)
	}
}
