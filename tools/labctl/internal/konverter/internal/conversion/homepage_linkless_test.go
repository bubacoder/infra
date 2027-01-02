package conversion

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
)

func TestLinklessHomepageLabelsAreOmitted(t *testing.T) {
	bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/homepage-linkless.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	bundle.Project.Services["worker"].Labels["homepage.widget.key"] = "synthetic-secret"
	result, err := ConvertWithOptions(bundle.Project, Options{HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "synthetic-secret") || strings.Contains(string(data), "konverter.homepage/catalog-entry") {
			t.Fatal("linkless labels produced a catalog entry or leaked widget data")
		}
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == "homepage-discovery-unavailable" {
			return
		}
	}
	t.Fatal("missing diagnostic for omitted linkless card")
}
