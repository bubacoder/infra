package compose

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// ConfigFileReplacement selects an already snapshotted file, never a new mount.
// Source is lexical and relative to the Compose directory at this boundary.
type ConfigFileReplacement struct {
	Target string `yaml:"target"`
	Source string `yaml:"source"`
}

func (r ConfigFileReplacement) Validate() error {
	if !path.IsAbs(r.Target) || path.Clean(r.Target) != r.Target || r.Target == "/" ||
		strings.ContainsAny(r.Target, "\x00\r\n\t") {
		return fmt.Errorf("config replacement requires a clean absolute file target")
	}
	if r.Source == "" || filepath.IsAbs(r.Source) || filepath.Clean(r.Source) != r.Source ||
		r.Source == "." || r.Source == ".." || strings.HasPrefix(r.Source, "../") {
		return fmt.Errorf("config replacement requires a clean stack-relative source")
	}
	return nil
}

func snapshotConfigReplacements(directory string, replacements map[string][]ConfigFileReplacement, metadata *projectinput.Metadata) error {
	if len(replacements) == 0 {
		return nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	names := make([]string, 0, len(replacements))
	for name := range replacements {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, exists := metadata.Environment[name]; !exists || len(replacements[name]) == 0 {
			return fmt.Errorf("config replacements require an existing service and nonempty entries")
		}
		seen := map[string]bool{}
		for _, entry := range replacements[name] {
			if err := entry.Validate(); err != nil {
				return err
			}
			if seen[entry.Target] {
				return fmt.Errorf("duplicate config replacement target")
			}
			seen[entry.Target] = true
			var selected *projectinput.ConfigFile
			matches := 0
			for i := range metadata.Configs[name] {
				for j := range metadata.Configs[name][i].Files {
					file := &metadata.Configs[name][i].Files[j]
					if file.Target == entry.Target {
						selected = file
						matches++
					}
				}
			}
			if matches != 1 {
				return fmt.Errorf("config replacement must match exactly one snapshotted config file")
			}
			info, err := os.Stat(selected.Identity)
			if err != nil {
				return err
			}
			aliases := 0
			for _, mounts := range metadata.Configs {
				for _, mount := range mounts {
					for _, file := range mount.Files {
						other, err := os.Stat(file.Identity)
						if err != nil {
							return err
						}
						if os.SameFile(info, other) {
							aliases++
						}
					}
				}
			}
			if aliases != 1 {
				return fmt.Errorf("config replacement target must not be shared across mounts or services")
			}
			f, err := root.OpenFile(entry.Source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			fileInfo, statErr := f.Stat()
			if statErr != nil {
				f.Close()
				return statErr
			}
			if !fileInfo.Mode().IsRegular() || fileInfo.Size() > configLimit {
				f.Close()
				return fmt.Errorf("config replacements require regular files no larger than 1MiB")
			}
			data, readErr := io.ReadAll(io.LimitReader(f, configLimit+1))
			closeErr := f.Close()
			if readErr != nil {
				return readErr
			}
			if closeErr != nil {
				return closeErr
			}
			if len(data) > configLimit {
				return fmt.Errorf("config replacement exceeds 1MiB")
			}
			// Preserve original identity/key/target for deduplication and mounts.
			// Record the additional input separately for output protection.
			selected.Content = data
			selected.ReplacementSource = filepath.Join(directory, entry.Source)
			metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{
				Code: "config-replacement", Path: "services." + name + ".volumes",
				Message: "explicit Kubernetes-only file replacement changes one config snapshot; Docker inputs and mount layout are unchanged; replacement bytes are stored in a plaintext ConfigMap",
			})
		}
	}
	return nil
}
