package manifest

import (
	"bytes"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer/json"
)

// Encode serializes resources in caller-supplied order as YAML documents.
// It performs no filesystem access and returns no partial output on failure.
func Encode(objects []runtime.Object) ([]byte, error) {
	serializer := json.NewSerializerWithOptions(json.DefaultMetaFactory, nil, nil, json.SerializerOptions{Yaml: true})
	var output bytes.Buffer
	for i, object := range objects {
		if object == nil {
			return nil, fmt.Errorf("cannot serialize nil resource")
		}
		if i > 0 {
			output.WriteString("---\n")
		}
		if err := serializer.Encode(object, &output); err != nil {
			return nil, err
		}
	}
	return output.Bytes(), nil
}
