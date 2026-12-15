package compose

import (
	"context"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

func TestSecretMappingReplacesSourceBeforeInterpolation(t *testing.T) {
	filename := writeCompose(t, "services:\n  web:\n    image: nginx:stable\n    secrets: [oauth]\nsecrets:\n  oauth:\n    file: ${UNAVAILABLE_SOURCE_PATH:?must not evaluate this secret source}\n")
	options := Options{Filename: filename, SecretMappings: map[string]projectinput.SecretReference{"oauth": {Name: "existing-secret", Key: "client-secret"}}}
	bundle, err := LoadBundle(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Project.Secrets["oauth"].File != "" || bundle.Project.Secrets["oauth"].Name != "existing-secret" || !bundle.Project.Secrets["oauth"].External {
		t.Fatal("original secret source survived explicit override")
	}
	options.SecretMappings = nil
	if _, err := LoadBundle(context.Background(), options); err == nil {
		t.Fatal("unmapped secret file source must still be rejected")
	}
	options.SecretMappings = map[string]projectinput.SecretReference{"typo": {Name: "existing", Key: "value"}}
	if _, err := LoadBundle(context.Background(), options); err == nil {
		t.Fatal("unknown mapping key silently accepted")
	}
}
