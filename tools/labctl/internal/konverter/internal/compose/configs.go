package compose

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
)

const configLimit = 1024 * 1024

// lexicalPath removes redundant separators/dots but retains .. so a symlink
// followed by .. keeps its actual filesystem meaning.
func lexicalPath(source string) string {
	var parts []string
	for _, part := range strings.Split(source, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "/")
}

func snapshotConfigs(project *types.Project, metadata *projectinput.Metadata) error {
	cache := map[string][]byte{}
	for _, name := range project.ServiceNames() {
		service := project.Services[name]
		for index, volume := range service.Volumes {
			source := lexicalPath(volume.Source)
			if volume.Type != "bind" || filepath.IsAbs(volume.Source) || (source != "config" && !strings.HasPrefix(source, "config/")) {
				continue
			}
			if volume.Bind != nil && (volume.Bind.Propagation != "" && volume.Bind.Propagation != "rprivate" && volume.Bind.Propagation != "private") {
				return fmt.Errorf("service %s: config mounts cannot use host mount propagation", name)
			}
			mount := projectinput.ConfigMount{VolumeIndex: index}
			active := map[string]bool{}
			var scan func(string, string, string) error
			scan = func(filename, relative, target string) error {
				identity, err := filepath.EvalSymlinks(filename)
				if err != nil {
					if errors.Is(err, syscall.ELOOP) {
						metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "symlink-cycle", Path: "services." + name + ".volumes", Message: "skipped a config symlink cycle"})
						return nil
					}
					return err
				}
				info, err := os.Stat(identity)
				if err != nil {
					return err
				}
				if info.IsDir() {
					if active[identity] {
						metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "symlink-cycle", Path: "services." + name + ".volumes", Message: "skipped a config directory symlink cycle"})
						return nil
					}
					active[identity] = true
					defer delete(active, identity)
					entries, err := os.ReadDir(identity)
					if err != nil {
						return err
					}
					for _, entry := range entries {
						if err := scan(filename+"/"+entry.Name(), relative+"/"+entry.Name(), path.Join(target, entry.Name())); err != nil {
							return err
						}
					}
					return nil
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("service %s: config sources must be regular files or directories", name)
				}
				data, cached := cache[identity]
				if !cached {
					file, err := os.Open(identity)
					if err != nil {
						return err
					}
					var readErr error
					data, readErr = io.ReadAll(io.LimitReader(file, configLimit+1))
					closeErr := file.Close()
					if readErr != nil {
						return readErr
					}
					if closeErr != nil {
						return closeErr
					}
					if len(data) > configLimit {
						return fmt.Errorf("service %s: config file exceeds 1MiB; use a PersistentVolume", name)
					}
					cache[identity] = data
				}
				key := strings.TrimPrefix(relative, "config/")
				mount.Files = append(mount.Files, projectinput.ConfigFile{Identity: identity, Relative: relative, Key: key, Target: target, Content: data})
				return nil
			}
			if err := scan(project.WorkingDir+"/"+volume.Source, source, volume.Target); err != nil {
				return fmt.Errorf("service %s config mount %d: %w", name, index, err)
			}
			if len(mount.Files) == 0 {
				return fmt.Errorf("service %s: empty config directory has no files to project; add a file or use a storage volume", name)
			}
			metadata.Configs[name] = append(metadata.Configs[name], mount)
		}
	}
	return nil
}
