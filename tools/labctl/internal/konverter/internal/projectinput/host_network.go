package projectinput

import (
	"strings"

	"github.com/compose-spec/compose-go/v2/types"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// HostNetworkLabel acknowledges the node-network access requested by host mode.
const HostNetworkLabel = "konverter.host-network"

// ValidateHostNetworkAcknowledgement never infers host access from a label alone.
// It is shared by the loader (before config reads) and normalized conversion.
func ValidateHostNetworkAcknowledgement(name, mode string, labels types.Labels) error {
	present := false
	value := ""
	for key, labelValue := range labels {
		if !strings.EqualFold(key, HostNetworkLabel) {
			continue
		}
		if present {
			return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "duplicate case-insensitive host-network acknowledgement"}
		}
		present, value = true, labelValue
	}
	if mode == "host" && (!present || value != "true") {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".network_mode", Message: "network_mode host requires explicit konverter.host-network: \"true\" acknowledgement of node-network access"}
	}
	if present && mode != "host" {
		return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "konverter.host-network is valid only with network_mode host; a label never enables host networking by itself"}
	}
	return nil
}
