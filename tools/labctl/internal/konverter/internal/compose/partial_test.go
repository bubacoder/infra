package compose

import (
	"context"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"strings"
	"testing"
)

func TestPartialOmissionsAreExplicitAndBounded(t *testing.T) {
	content := "services:\n  worker:\n    image: nginx:stable\n    devices: ['/dev/example']\n    env_file: /does-not-exist.env\n    environment: {MODE: test}\n    depends_on: [absent]\n    networks: {proxy: {aliases: [alternate]}}\nnetworks: {proxy: {driver: bridge}}\n"
	filename := writeCompose(t, content)
	if _, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium"}); err == nil {
		t.Fatal("unsupported omissions must still fail by default")
	}
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium", AllowUnsupported: true, Devices: devicepolicy.Options{Policy: "disabled"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Metadata.Diagnostics) != 3 || !bundle.Metadata.DeviceDeclarations["worker"] {
		t.Fatalf("every omitted field needs a diagnostic: %v", bundle.Metadata.Diagnostics)
	}
	for _, field := range []string{"privileged: 'false'", "volumes: ['/srv/data:/data:ro,rw']", "security_opt: [unknown]"} {
		filename := writeCompose(t, "services:\n  worker:\n    image: nginx:stable\n    "+field+"\n")
		if _, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: true}); err == nil {
			t.Fatal("partial conversion must not bypass safety/unknown-field checks")
		}
	}
	filename = writeCompose(t, "services: {worker: {image: nginx:stable}}\n---\ninclude: /does-not-exist.yaml\n")
	if _, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: true}); err == nil || !strings.Contains(err.Error(), "single Compose document") {
		t.Fatal("partial mode must not swallow a second document")
	}
}
