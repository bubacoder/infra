package compose

import (
	"context"
	"strings"
	"testing"
)

func TestPidsLimitWarningBeforeInterpretation(t *testing.T) {
	for _, value := range []string{"200", "-1", "0", "null", "'${UNSET_PIDS:?withheld}'", "'withheld'"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    pids_limit: "+value+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
			if err != nil {
				t.Fatal(err)
			}
			if len(bundle.Metadata.Diagnostics) != 1 || bundle.Metadata.Diagnostics[0].Code != "unsupported-omitted" || bundle.Metadata.Diagnostics[0].Path != "services.worker.pids_limit" || strings.Contains(bundle.Metadata.Diagnostics[0].Message, "withheld") {
				t.Fatal("expected one value-free PID-limit warning")
			}
		}
	}
}
