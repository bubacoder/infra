package compose

import (
	"context"
	"strings"
	"testing"
)

func TestCPUSharesWarningOnlyBeforeInterpretation(t *testing.T) {
	for _, value := range []string{"512", "0", "null", "'${MISSING_CPU_WEIGHT:?synthetic-value-withheld}'", "'synthetic-value-withheld'"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    cpu_shares: "+value+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
			if err != nil {
				t.Fatalf("CPU shares must be omitted before interpretation: %v", err)
			}
			if bundle.Project.Services["worker"].CPUShares != 0 {
				t.Fatal("CPU shares reached normalized project")
			}
			if len(bundle.Metadata.Diagnostics) != 1 || bundle.Metadata.Diagnostics[0].Code != "unsupported-omitted" || bundle.Metadata.Diagnostics[0].Path != "services.worker.cpu_shares" || strings.Contains(bundle.Metadata.Diagnostics[0].Message, "withheld") {
				t.Fatal("expected one value-free CPU-share omission warning")
			}
		}
	}
}

func TestCPUSharesOmissionKeepsOtherResourceValidation(t *testing.T) {
	for _, field := range []string{"cpus: 1", "mem_limit: 512m"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    cpu_shares: 512\n    "+field+"\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
			key, _, _ := strings.Cut(field, ":")
			if err == nil || !strings.Contains(err.Error(), "services.worker."+key) {
				t.Fatalf("other resource declarations must still fail: %v", err)
			}
		}
	}
}
