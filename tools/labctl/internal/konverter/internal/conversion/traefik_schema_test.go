package conversion

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestIngressRouteUpstreamSchema(t *testing.T) {
	data, err := os.ReadFile("../../testdata/go/schemas/ingressroute-v3.6.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	strictProperties(document)
	compiler := jsonschema.NewCompiler()
	const location = "https://konverter.invalid/schemas/ingressroute.json"
	if err := compiler.AddResource(location, document); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(location)
	if err != nil {
		t.Fatal(err)
	}
	project, err := compose.Load(context.Background(), compose.Options{Filename: "../../testdata/go/traefik.yaml", Environment: map[string]string{"MYDOMAIN": "example.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-multiple-backends.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	multiple, err := ConvertWithOptions(bundle.Project, Options{NetworkPolicy: "cilium", Input: &bundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	result.Objects = append(result.Objects, multiple.Objects...)
	transportBundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/traefik-transports.yaml", NetworkPolicy: "cilium"})
	if err != nil {
		t.Fatal(err)
	}
	transports, err := ConvertWithOptions(transportBundle.Project, Options{NetworkPolicy: "cilium", Input: &transportBundle.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	result.Objects = append(result.Objects, transports.Objects...)
	var count int
	for _, object := range result.Objects {
		route, ok := object.(*ingressRoute)
		if !ok {
			continue
		}
		// Also exercise non-default optional fields against the upstream schema.
		route.Spec.TLS = &routeTLS{CertResolver: "example"}
		route.Spec.Routes[0].Priority = 42
		value := objectMap(t, route)
		if err := schema.Validate(value); err != nil {
			t.Fatal(err)
		}
		value["spec"].(map[string]any)["unsupportedField"] = true
		if err := schema.Validate(value); err == nil {
			t.Fatal("regression schema must reject unknown output fields")
		}
		count++
	}
	if count != 8 {
		t.Fatalf("expected to validate 8 IngressRoutes, got %d", count)
	}
}

func strictProperties(value any) {
	switch value := value.(type) {
	case map[string]any:
		if _, ok := value["properties"]; ok {
			value["additionalProperties"] = false
		}
		for _, child := range value {
			strictProperties(child)
		}
	case []any:
		for _, child := range value {
			strictProperties(child)
		}
	}
}
