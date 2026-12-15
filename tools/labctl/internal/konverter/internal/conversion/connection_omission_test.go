package conversion

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

func TestExplicitConnectionOmission(t *testing.T) {
	project := projectWith(types.ServiceConfig{
		ContainerSpec: types.ContainerSpec{
			Image: "example.invalid/worker:1",
			Labels: types.Labels{
				"konverter.connect.backend.service": "backend/worker",
				"konverter.connect.backend.ports":   "11434/tcp",
			},
		},
	})
	converted, _, diagnostics, err := applyWorkloadOverrides(project, nil, map[string]WorkloadOverride{
		"worker": {OmitConnections: []string{"backend"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Services["worker"].Labels) != 0 || len(project.Services["worker"].Labels) != 2 || len(diagnostics) != 1 {
		t.Fatal("omission failed or mutated original labels")
	}
	for _, ids := range [][]string{{"missing"}, {"backend", "backend"}} {
		if _, _, _, err := applyWorkloadOverrides(project, nil, map[string]WorkloadOverride{
			"worker": {OmitConnections: ids},
		}); err == nil {
			t.Fatal("invalid connection omission accepted")
		}
	}
}
