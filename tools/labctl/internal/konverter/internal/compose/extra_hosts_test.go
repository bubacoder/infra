package compose

import (
	"context"
	"strings"
	"testing"
)

func TestExtraHostsOmittedBeforeInterpretation(t *testing.T) {
	for _, declaration := range []string{
		"['host.docker.internal:host-gateway']",
		"{'synthetic-host-withheld': '192.0.2.10'}",
		"['${UNSET_HOST:?synthetic-value-withheld}']",
		"['not valid host syntax synthetic-value-withheld']",
		"[]", "{}", "null", "7",
	} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    extra_hosts: "+declaration+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
			if err != nil {
				t.Fatalf("extra_hosts must be omitted before interpolation/schema parsing: %v", err)
			}
			if bundle.Project.Services["worker"].ExtraHosts != nil {
				t.Fatal("extra_hosts reached normalized project")
			}
			if len(bundle.Metadata.Diagnostics) != 1 || bundle.Metadata.Diagnostics[0].Code != "unsupported-omitted" || bundle.Metadata.Diagnostics[0].Path != "services.worker.extra_hosts" || strings.Contains(bundle.Metadata.Diagnostics[0].Message, "withheld") {
				t.Fatal("expected one value-free omission warning")
			}
		}
	}
}

func TestExtraHostsOmissionDoesNotBypassOtherValidation(t *testing.T) {
	for _, partial := range []bool{false, true} {
		filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    extra_hosts: ['${UNSET_HOST:?not-read}']\n    mem_limit: 512m\n")
		_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
		if err == nil || !strings.Contains(err.Error(), "services.worker.mem_limit") {
			t.Fatalf("other unsupported settings must still fail: %v", err)
		}
	}
}

func TestExtraHostsOmittedFromAnchoredServices(t *testing.T) {
	filename := writeCompose(t, "x-template: &template\n  image: example.invalid/synthetic:1\n  extra_hosts: ['${UNSET_HOST:?not-read}']\nservices:\n  worker: *template\n  other:\n    <<: *template\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Metadata.Diagnostics) != 2 || bundle.Metadata.Diagnostics[0].Path != "services.other.extra_hosts" || bundle.Metadata.Diagnostics[1].Path != "services.worker.extra_hosts" {
		t.Fatal("anchored hosts must be omitted once per service in deterministic order")
	}
	for _, service := range bundle.Project.Services {
		if service.ExtraHosts != nil {
			t.Fatal("anchored hosts were not removed")
		}
	}
}
