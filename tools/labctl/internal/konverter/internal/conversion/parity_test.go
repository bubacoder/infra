package conversion

import (
	"context"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestFullSupportedPipelineFixture(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/parity/compose.yaml", ClusterEnvPath: "../../testdata/go/parity/env/cluster", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(bundle.Project, Options{NetworkPolicy: "cilium", Input: &bundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	cms := map[string]*corev1.ConfigMap{}
	for _, object := range result.Objects {
		kind := object.GetObjectKind().GroupVersionKind().Kind
		kinds[kind]++
		switch object := object.(type) {
		case *corev1.ConfigMap:
			cms[object.Name] = object
		case *ingressRoute:
			if object.Spec.Routes[0].Match != "Host(`metrics.example.invalid`)" {
				t.Fatal("per-service environment was not used for routing")
			}
		case *unstructured.Unstructured:
			if object.GetNamespace() != "parity-demo" {
				t.Fatal("wrong network policy namespace")
			}
		}
	}
	if kinds["Namespace"] != 1 || kinds["Deployment"] != 2 || kinds["ConfigMap"] != 2 || kinds["Service"] != 2 || kinds["IngressRoute"] != 1 || kinds["CiliumNetworkPolicy"] != 2 {
		t.Fatalf("feature interaction resources missing: %v", kinds)
	}
	for _, object := range result.Objects {
		deployment, ok := object.(*appsv1.Deployment)
		if !ok {
			continue
		}
		pod := deployment.Spec.Template.Spec
		volumes := map[string]corev1.Volume{}
		for _, volume := range pod.Volumes {
			volumes[volume.Name] = volume
		}
		for _, mount := range pod.Containers[0].VolumeMounts {
			volume, exists := volumes[mount.Name]
			if !exists {
				t.Fatal("mount refers to missing pod volume")
			}
			if volume.ConfigMap != nil {
				cm := cms[volume.ConfigMap.Name]
				if cm == nil {
					t.Fatal("volume refers to missing ConfigMap")
				}
				if _, ok := cm.Data[mount.SubPath]; !ok {
					if _, ok := cm.BinaryData[mount.SubPath]; !ok {
						t.Fatal("missing subPath key")
					}
				}
			}
		}
	}
}
