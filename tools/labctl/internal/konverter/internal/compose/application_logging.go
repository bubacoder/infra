package compose

import (
	"fmt"
	"path"
	"regexp"
	"sort"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

type applicationLogging struct {
	Version  int                              `yaml:"version"`
	Services map[string]applicationLogService `yaml:"services"`
}

type applicationLogService struct {
	Files          []projectinput.LogFileSource `yaml:"files"`
	RelayRunAsRoot bool                         `yaml:"relayRunAsRoot"`
	RelayDisabled  bool                         `yaml:"relayDisabled"`
}

var logFilePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*\.log$`)

func applyApplicationLogging(config applicationLogging, metadata *projectinput.Metadata) error {
	names := make([]string, 0, len(config.Services))
	for name := range config.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		service := config.Services[name]
		if !serviceIdentifier.MatchString(name) {
			return fmt.Errorf("application logging requires a valid service")
		}
		if _, ok := metadata.Environment[name]; !ok {
			return fmt.Errorf("application logging references an unknown service")
		}
		if service.RelayDisabled && (len(service.Files) > 0 || service.RelayRunAsRoot) {
			return fmt.Errorf("application logging relayDisabled cannot select files or relayRunAsRoot")
		}
		if len(service.Files) == 0 && !service.RelayDisabled {
			return fmt.Errorf("application logging requires file sources or relayDisabled")
		}
		if service.RelayDisabled {
			if metadata.LogRelayDisabled == nil {
				metadata.LogRelayDisabled = map[string]bool{}
			}
			metadata.LogRelayDisabled[name] = true
		}
		if len(service.Files) > 0 {
			if !service.RelayRunAsRoot {
				return fmt.Errorf("application logging file relay requires explicit relayRunAsRoot approval")
			}
			names := map[string]bool{}
			mounts := map[string]bool{}
			for _, source := range service.Files {
				if !serviceIdentifier.MatchString(source.Name) || names[source.Name] {
					return fmt.Errorf("application logging file sources require unique valid names")
				}
				if !path.IsAbs(source.Mount) || path.Clean(source.Mount) != source.Mount || source.Mount == "/" || mounts[source.Mount] {
					return fmt.Errorf("application logging file sources require unique clean absolute mount paths")
				}
				if !source.Dedicated || !logFilePattern.MatchString(source.Include) {
					return fmt.Errorf("application logging file source requires a dedicated volume and an explicit active .log filename")
				}
				names[source.Name] = true
				mounts[source.Mount] = true
			}
			if metadata.LogFiles == nil {
				metadata.LogFiles = map[string][]projectinput.LogFileSource{}
			}
			if metadata.LogRelayRoot == nil {
				metadata.LogRelayRoot = map[string]bool{}
			}
			metadata.LogFiles[name] = append([]projectinput.LogFileSource(nil), service.Files...)
			metadata.LogRelayRoot[name] = true
		} else if service.RelayRunAsRoot {
			return fmt.Errorf("application logging relayRunAsRoot requires file sources")
		}
	}
	return nil
}
