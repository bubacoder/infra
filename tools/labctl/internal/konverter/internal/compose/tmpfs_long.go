package compose

import (
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/format"
	"github.com/compose-spec/compose-go/v2/types"
)

// Validate before compose-go can normalize away duplicate mounts or explicit
// zero-valued options (notably mode: 0), and before referenced files are read.
func checkLongTmpfs(service map[string]any, name string, allowInterpolation bool) error {
	invalid := func() error {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".volumes", Message: "long-form tmpfs supports only a clean absolute non-root target and optional positive size; mode, ownership, source, read_only and other options are unsupported; duplicate tmpfs mount targets are forbidden"}
	}
	type mount struct {
		target string
		tmpfs  bool
	}
	var mounts []mount
	entries, _ := service["volumes"].([]any)
	for _, entry := range entries {
		switch entry := entry.(type) {
		case string:
			if allowInterpolation && strings.Contains(entry, "$") {
				continue
			}
			volume, err := format.ParseVolume(entry)
			if err == nil {
				mounts = append(mounts, mount{volume.Target, false})
			}
		case map[string]any:
			target, _ := entry["target"].(string)
			kind, _ := entry["type"].(string)
			if kind != "tmpfs" {
				mounts = append(mounts, mount{target, false})
				continue
			}
			for key := range entry {
				if key != "type" && key != "target" && key != "tmpfs" {
					return invalid()
				}
			}
			if !(allowInterpolation && strings.Contains(target, "$")) {
				parsed, size, err := projectinput.ParseTmpfs(target)
				if err != nil || parsed != target || size != nil {
					return invalid()
				}
			}
			if value, exists := entry["tmpfs"]; exists {
				options, ok := value.(map[string]any)
				if !ok {
					return invalid()
				}
				for key, value := range options {
					if key != "size" {
						return invalid()
					}
					if text, ok := value.(string); ok && allowInterpolation && strings.Contains(text, "$") {
						continue
					}
					switch value.(type) {
					case int, int64, uint64, string:
					default:
						return invalid()
					}
					var bytes types.UnitBytes
					if err := bytes.DecodeMapstructure(value); err != nil || bytes <= 0 {
						return invalid()
					}
				}
			}
			mounts = append(mounts, mount{target, true})
		}
	}
	var short []any
	switch values := service["tmpfs"].(type) {
	case string:
		short = []any{values}
	case []any:
		short = values
	}
	for _, value := range short {
		if text, ok := value.(string); ok {
			if allowInterpolation && strings.Contains(text, "$") {
				continue
			}
			if target, _, err := projectinput.ParseTmpfs(text); err == nil {
				mounts = append(mounts, mount{target, true})
			}
		}
	}
	seen := map[string]bool{}
	for _, mount := range mounts {
		if mount.target == "" || (allowInterpolation && strings.Contains(mount.target, "$")) {
			continue
		}
		if previous, exists := seen[mount.target]; exists && (previous || mount.tmpfs) {
			return invalid()
		}
		seen[mount.target] = mount.tmpfs
	}
	return nil
}
