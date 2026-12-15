package compose

import (
	"context"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
)

func composeDeviceOptions(policy string) devicepolicy.Options {
	return devicepolicy.Options{Policy: policy, Profiles: map[string]devicepolicy.Profile{
		"render": {Sharing: "shared", Mappings: []devicepolicy.Mapping{{Source: "/dev/dri/renderD128", Target: "/dev/dri/renderD128", Permissions: "rwm"}}, Resource: devicepolicy.Resource{Name: "example.com/render", Quantity: 1}},
	}}
}

func TestDisabledDevicesOmittedBeforeInterpolation(t *testing.T) {
	for _, partial := range []bool{false, true} {
		filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    devices: ['${MISSING_DEVICE:?withheld}']\n    x-kubernetes: {deviceProfile: render}\n")
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Devices: composeDeviceOptions("disabled")})
		if err != nil || !bundle.Metadata.DeviceDeclarations["worker"] || bundle.Project.Services["worker"].Devices != nil {
			t.Fatalf("disabled policy must snapshot omission without interpreting device values: %v", err)
		}
		if _, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial}); err == nil || strings.Contains(err.Error(), "withheld") {
			t.Fatalf("default policy must reject rather than interpolate or partially omit: %v", err)
		}
	}
}

func TestDeviceLabelsValidatedBeforeConfigReads(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, policy := range []string{"enabled", "disabled"} {
			for _, extension := range []string{"{deviceProfile: unknown}", "{deviceProfile: 'withheld malformed'}", "{deviceProfile: render, typo: true}"} {
				filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    devices: ['/dev/dri/renderD128']\n    x-kubernetes: "+extension+"\n    volumes: ['./config/missing:/fixture']\n")
				_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Devices: composeDeviceOptions(policy)})
				if err == nil || strings.Contains(err.Error(), "missing") || strings.Contains(err.Error(), "withheld") {
					t.Fatalf("invalid device label must fail before config reads without values: %v", err)
				}
			}
		}
	}
}

func TestEnabledDeviceDeclarationForms(t *testing.T) {
	for _, devices := range []string{"['/dev/dri/renderD128']", "['/dev/dri/renderD128:/dev/dri/renderD128:mwr']", "[{source: /dev/dri/renderD128, target: /dev/dri/renderD128, permissions: rwm}]"} {
		filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    devices: "+devices+"\n    x-kubernetes: {deviceProfile: render}\n")
		if _, err := LoadBundle(context.Background(), Options{Filename: filename, Devices: composeDeviceOptions("enabled")}); err != nil {
			t.Fatalf("exact normalized device forms should match: %v", err)
		}
	}
}
