package compose

import (
	"context"
	"strings"
	"testing"
)

func TestHostNetworkLoadAcknowledgement(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, extension := range []string{
			"{hostNetwork: true}",
			"\n      hostNetwork: true",
		} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    network_mode: '${SYNTHETIC_MODE}'\n    x-kubernetes: "+extension+"\n")
			bundle, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium", AllowUnsupported: partial, Environment: map[string]string{"SYNTHETIC_MODE": "host", "SYNTHETIC_ACK": "true"}})
			if err != nil || bundle.Project.Services["worker"].NetworkMode != "host" || len(bundle.Project.Services["worker"].Networks) != 0 {
				t.Fatalf("acknowledged host mode must survive normalization: %v", err)
			}
		}
	}
}

func TestHostNetworkLoadInvalidBeforeConfigReads(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, settings := range []string{
			"network_mode: host",
			"network_mode: host\n    labels: {konverter.host-network: 'false'}",
			"network_mode: host\n    labels: {konverter.host-network: withheld}",
			"labels: {konverter.host-network: 'true'}",
			"network_mode: none\n    labels: {konverter.host-network: 'true'}",
			"network_mode: host\n    labels: ['konverter.host-network=true', 'Konverter.Host-Network=true']",
		} {
			filename := writeCompose(t, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    "+settings+"\n    volumes: ['./config/missing:/synthetic']\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, NetworkPolicy: "cilium", AllowUnsupported: partial})
			if err == nil || strings.Contains(err.Error(), "withheld") || strings.Contains(err.Error(), "missing") || (!strings.Contains(err.Error(), "network") && !strings.Contains(err.Error(), "Konverter")) {
				t.Fatalf("bad acknowledgement must fail without reading config or logging values: %v", err)
			}
		}
	}
}
