package konverter

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/conversion"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"go.yaml.in/yaml/v4"
)

type stackProfileOptions struct {
	File    string `yaml:"file"`
	Missing string `yaml:"missing"`
}

func (o stackProfileOptions) validate() error {
	if !safeProfilePath(o.File) || (o.Missing != "ignore" && o.Missing != "error") {
		return fmt.Errorf("stackProfile requires a clean relative file and missing: ignore or error")
	}
	return nil
}

func safeProfilePath(path string) bool {
	return path != "" && !filepath.IsAbs(path) && filepath.Clean(path) == path &&
		path != "." && path != ".." && !strings.HasPrefix(path, "../")
}

// Only the input boundary reads files. Root confinement and explicit size limits
// apply even when a profile or access file is a symlink.
func readProfileFile(root *os.Root, path string) ([]byte, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return nil, fmt.Errorf("stack profile inputs must be regular files no larger than 64 KiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	if err == nil && len(b) > 64*1024 {
		err = fmt.Errorf("stack profile input exceeds 64 KiB")
	}
	return b, err
}

func decodeProfile(data []byte, dst any) error {
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("invalid stack profile/access schema: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("stack profile/access requires exactly one YAML document")
	}
	return nil
}

type loadedStackProfile struct {
	Access            map[string]conversion.ServiceAccess
	Resources         map[string]conversion.ServiceResources
	SecretEnvironment map[string]map[string]projectinput.SecretReference
	OmitEnvironment   map[string][]string
	ConfigFiles       map[string][]compose.ConfigFileReplacement
}

func loadStackProfile(composeFile string, options *stackProfileOptions) (*loadedStackProfile, []string, error) {
	if options == nil {
		return nil, nil, nil
	}
	if err := options.validate(); err != nil {
		return nil, nil, err
	}
	directory := filepath.Dir(composeFile)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	data, err := readProfileFile(root, options.File)
	if err != nil {
		// Ignore only a missing profile path, not an existing dangling link.
		if os.IsNotExist(err) {
			if _, statErr := root.Lstat(options.File); os.IsNotExist(statErr) {
				if options.Missing == "ignore" {
					return nil, nil, nil
				}
				return nil, nil, fmt.Errorf("%w: %w", ErrRequiredStackProfileMissing, err)
			}
		}
		return nil, nil, err
	}
	var profile struct {
		Version           int                                                `yaml:"version"`
		Access            *string                                            `yaml:"access"`
		ConfigFiles       map[string][]compose.ConfigFileReplacement         `yaml:"configFiles"`
		Resources         map[string]conversion.ServiceResources             `yaml:"resources"`
		SecretEnvironment map[string]map[string]projectinput.SecretReference `yaml:"secretEnvironment"`
		OmitEnvironment   map[string][]string                                `yaml:"omitEnvironment"`
	}
	if err := decodeProfile(data, &profile); err != nil {
		return nil, nil, err
	}
	if profile.Version != 1 || (profile.Access == nil && len(profile.ConfigFiles) == 0 && len(profile.Resources) == 0 && len(profile.SecretEnvironment) == 0 && len(profile.OmitEnvironment) == 0) {
		return nil, nil, fmt.Errorf("stack profile requires version: 1 and a supported declaration")
	}
	result := &loadedStackProfile{ConfigFiles: profile.ConfigFiles, Resources: profile.Resources, SecretEnvironment: profile.SecretEnvironment, OmitEnvironment: profile.OmitEnvironment}
	inputs := []string{filepath.Join(directory, options.File)}
	for name, entries := range result.ConfigFiles {
		if len(entries) == 0 {
			return nil, nil, fmt.Errorf("configFiles requires nonempty entries per service")
		}
		for i := range entries {
			if err := entries[i].Validate(); err != nil {
				return nil, nil, err
			}
			entries[i].Source = filepath.Join(filepath.Dir(options.File), entries[i].Source)
		}
		result.ConfigFiles[name] = entries
	}
	if profile.Access == nil {
		return result, inputs, nil
	}
	if !safeProfilePath(*profile.Access) {
		return nil, nil, fmt.Errorf("access must name a clean relative file")
	}
	accessPath := filepath.Join(filepath.Dir(options.File), *profile.Access)
	data, err = readProfileFile(root, accessPath)
	if err != nil {
		return nil, nil, err
	}
	var access struct {
		Version  int                                 `yaml:"version"`
		Services map[string]conversion.ServiceAccess `yaml:"services"`
	}
	if err := decodeProfile(data, &access); err != nil {
		return nil, nil, err
	}
	if access.Version != 1 || len(access.Services) == 0 {
		return nil, nil, fmt.Errorf("access requires version: 1 and nonempty services")
	}
	for _, entry := range access.Services {
		if err := conversion.ValidateServiceAccess(entry); err != nil {
			return nil, nil, err
		}
	}
	result.Access = access.Services
	return result, append(inputs, filepath.Join(directory, accessPath)), nil
}
