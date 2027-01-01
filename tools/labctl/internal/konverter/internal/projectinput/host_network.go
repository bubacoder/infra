package projectinput

import (
	"strings"

	"github.com/compose-spec/compose-go/v2/types"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// HostNetworkLabel acknowledges the node-network access requested by host mode.
const HostNetworkLabel = "konverter.host-network"

// HostNetworkOptionalLabel marks an explicit x-kubernetes acknowledgement that
// may be inert when a profile selects network_mode none.
const HostNetworkOptionalLabel = "konverter.host-network-optional"

// ValidateHostNetworkAcknowledgement never infers host access from a label alone.
// It is shared by the loader (before config reads) and normalized conversion.
func ValidateHostNetworkAcknowledgement(name, mode string, labels types.Labels) error {
	present, optional := false, false
	value, optionalValue := "", ""
	for key, labelValue := range labels {
		switch {
		case strings.EqualFold(key, HostNetworkLabel):
			if present {
				return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "duplicate case-insensitive host-network acknowledgement"}
			}
			present, value = true, labelValue
		case strings.EqualFold(key, HostNetworkOptionalLabel):
			if optional {
				return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "duplicate case-insensitive optional host-network acknowledgement"}
			}
			optional, optionalValue = true, labelValue
		}
	}
	if mode == "host" && !((present && value == "true") || (optional && optionalValue == "true")) {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".network_mode", Message: "network_mode host requires explicit konverter.host-network: \"true\" acknowledgement of node-network access"}
	}
	if present && mode != "host" && !(optional && optionalValue == "true" && mode == "none") {
		return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "konverter.host-network is valid only with network_mode host; a label never enables host networking by itself"}
	}
	if optional && mode != "host" && mode != "none" {
		return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".labels", Message: "optional host-network acknowledgement is only meaningful for host or none modes"}
	}
	return nil
}
