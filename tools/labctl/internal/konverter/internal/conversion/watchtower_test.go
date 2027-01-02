package conversion

import (
	"reflect"
	"testing"
)

func TestWatchtowerLabelIsOnlyOmittedMetadata(t *testing.T) {
	labels := baseTraefikLabels()
	baseline, err := Convert(traefikProject(labels))
	if err != nil {
		t.Fatal(err)
	}
	labels["com.centurylinklabs.watchtower.enable"] = "false"
	result, err := Convert(traefikProject(labels))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(baseline.Objects, result.Objects) {
		t.Fatal("Docker Watchtower label changed Kubernetes resources")
	}
	for _, d := range result.Diagnostics {
		if d.Code == "untranslated-metadata" && d.Path == "services.worker.labels.com.centurylinklabs.watchtower.enable" {
			return
		}
	}
	t.Fatal("expected an explicit metadata omission diagnostic")
}
