package compose

import (
	"context"
	"strings"
	"testing"
)

func TestUlimitsOmissionBeforeInterpretation(t *testing.T) {
	for _, value := range []string{"{nofile: 65536}", "{nofile: {soft: 65536, hard: 65536}, nproc: 200}", "'${UNSET_NOFILE:?withheld}'", "null", "{}"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    ulimits: "+value+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
			if err != nil {
				t.Fatal(err)
			}
			if len(bundle.Project.Services["worker"].Ulimits) != 0 || len(bundle.Metadata.Diagnostics) != 1 || bundle.Metadata.Diagnostics[0].Path != "services.worker.ulimits" || strings.Contains(bundle.Metadata.Diagnostics[0].Message, "withheld") {
				t.Fatal("expected value-free ulimits omission warning")
			}
		}
	}
}

func TestUlimitsOmissionPreservesOtherValidation(t *testing.T) {
	filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    ulimits:\n      nofile: 65536\n      nproc: 200\n    mem_limit: 512m\n")
	for _, partial := range []bool{false, true} {
		_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
		if err == nil || !strings.Contains(err.Error(), "mem_limit") {
			t.Fatalf("other resource settings must remain unsupported: %v", err)
		}
	}
}
