package compose

import (
	"fmt"
	"strings"

	"github.com/compose-spec/compose-go/v2/format"
	"github.com/compose-spec/compose-go/v2/types"
)

// Normalize undeclared named volumes to existing PVC references, checking short
// mount options before compose-go can normalize away contradictory declarations.
func normalizeServiceMounts(raw, service map[string]any, name string) error {
	volumes, _ := raw["volumes"].(map[string]any)
	if volumes == nil {
		volumes = map[string]any{}
	}
	entries, _ := service["volumes"].([]any)
	for _, entry := range entries {
		var volume types.ServiceVolumeConfig
		switch entry := entry.(type) {
		case string:
			parts := strings.Split(entry, ":")
			if len(parts) == 3 {
				if err := checkMountOptions(name, parts[2]); err != nil {
					return err
				}
			}
			var err error
			volume, err = format.ParseVolume(entry)
			if err != nil {
				return err
			}
		case map[string]any:
			volume.Type, _ = entry["type"].(string)
			volume.Source, _ = entry["source"].(string)
		}
		if volume.Type != "volume" || volume.Source == "" {
			continue
		}
		if _, exists := volumes[volume.Source]; !exists {
			volumes[volume.Source] = map[string]any{"external": true}
		}
	}
	if len(volumes) > 0 {
		raw["volumes"] = volumes
	}
	return nil
}

func checkMountOptions(name, options string) error {
	seenAccess, seenPropagation := false, false
	for _, option := range strings.Split(options, ",") {
		switch option {
		case "ro", "rw":
			if seenAccess {
				return fmt.Errorf("service %s: contradictory/repeated mount access options", name)
			}
			seenAccess = true
		case "rslave", "slave", "rshared", "shared", "rprivate", "private":
			if seenPropagation {
				return fmt.Errorf("service %s: contradictory mount propagation", name)
			}
			seenPropagation = true
		case "z", "Z", "nocopy":
		default:
			return fmt.Errorf("service %s: unsupported mount option", name)
		}
	}
	return nil
}
