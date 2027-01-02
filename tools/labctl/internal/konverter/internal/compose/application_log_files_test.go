package compose

import (
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v4"
)

func TestFileLoggingSnapshot(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"wildcard", "  - name: events\n    mount: /logs\n    include: '*.log'\n", true},
		{"filename", "  - name: events\n    mount: /logs\n    include: events.log\n", false},
		{"traversal", "  - name: events\n    mount: /logs/../data\n    include: '*.log'\n", true},
		{"unsafe pattern", "  - name: events\n    mount: /logs\n    include: '../*.log'\n", true},
		{"archive", "  - name: events\n    mount: /logs\n    include: '*.gz'\n", true},
		{"duplicate mount", "  - name: one\n    mount: /logs\n    include: a.log\n  - name: two\n    mount: /logs\n    include: b.log\n", true},
		{"duplicate name", "  - name: same\n    mount: /logs\n    include: a.log\n  - name: same\n    mount: /other\n    include: b.log\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := strings.ReplaceAll(tt.body, "    include:", "    dedicated: true\n    include:")
			content := "version: 1\nservices:\n  app:\n    relayRunAsRoot: true\n    files:\n" +
				"    " + strings.ReplaceAll(strings.TrimSuffix(body, "\n"), "\n", "\n    ") + "\n"
			var config applicationLogging
			if err := yaml.Unmarshal([]byte(content), &config); err != nil {
				t.Fatal(err)
			}
			metadata := projectinput.Metadata{Environment: map[string]types.Mapping{"app": {}}}
			err := applyApplicationLogging(config, &metadata)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && len(metadata.LogFiles["app"]) != 1 {
				t.Fatal("file source was not snapshotted")
			}
		})
	}
}

func TestFileLoggingRequiresExplicitApprovals(t *testing.T) {
	tests := []string{
		"version: 1\nservices:\n  app:\n    files:\n      - name: events\n        mount: /logs\n        include: events.log\n        dedicated: true\n",
		"version: 1\nservices:\n  app:\n    relayRunAsRoot: true\n    files:\n      - name: events\n        mount: /logs\n        include: events.log\n",
		"version: 1\nservices:\n  app:\n    relayDisabled: true\n    relayRunAsRoot: true\n",
		"version: 1\nservices:\n  app:\n    relayDisabled: true\n    files:\n      - name: events\n        mount: /logs\n        include: events.log\n        dedicated: true\n",
	}
	for _, content := range tests {
		var config applicationLogging
		if err := yaml.Unmarshal([]byte(content), &config); err != nil {
			t.Fatal(err)
		}
		metadata := projectinput.Metadata{Environment: map[string]types.Mapping{"app": {}}}
		if err := applyApplicationLogging(config, &metadata); err == nil {
			t.Fatal("file source accepted without explicit security approvals")
		}
	}
}
