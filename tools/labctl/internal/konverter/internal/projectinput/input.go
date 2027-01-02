// Package projectinput contains immutable loading snapshots that the normalized
// Compose model cannot represent: config bytes, lexical aliases and custom inputs.
// Conversion consumes these values without accessing the filesystem.
package projectinput

import (
	"github.com/compose-spec/compose-go/v2/types"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// ConfigFile captures one file's bytes and mount identity at the input boundary.
type ConfigFile struct {
	Identity          string // resolved filesystem identity, used only for deduplication
	Relative          string // lexical project-relative alias; never clean away symlink/..
	Key               string
	Target            string
	Content           []byte
	ReplacementSource string // Kubernetes-only replacement input; never emitted
}

// ConfigMount associates file snapshots with their original Compose volume.
type ConfigMount struct {
	VolumeIndex int
	Files       []ConfigFile
}

// SecretReference selects a pre-existing, same-namespace Kubernetes Secret key.
// It never contains secret values or a local source filename.
type SecretReference struct {
	Name string
	Key  string
}

// LogFileSource is an explicitly selected file stream in an application mount.
type LogFileSource struct {
	Name      string `yaml:"name"`
	Mount     string `yaml:"mount"`
	Include   string `yaml:"include"`
	Dedicated bool   `yaml:"dedicated"`
}

// WorkloadOverride describes explicitly selected Kubernetes-only deviations.
type WorkloadOverride struct {
	OmitReadOnlyMounts []string          `yaml:"omitReadOnlyMounts"`
	OmitWritableMounts []string          `yaml:"omitWritableMounts"`
	OmitPublishedPorts bool              `yaml:"omitPublishedPorts"`
	RouterMiddlewares  map[string]string `yaml:"routerMiddlewares"`
	OmitConnections    []string          `yaml:"omitConnections"`
	ReadinessCommand   []string          `yaml:"readinessCommand"`
	ReadinessHTTP      *HTTPReadiness    `yaml:"readinessHTTP"`
	BindSources        map[string]string `yaml:"bindSources"`
}

// HTTPReadiness targets only the Pod IP, with no custom host or headers.
type HTTPReadiness struct {
	Path string `yaml:"path"`
	Port int32  `yaml:"port"`
}

// Metadata preserves explicit declarations and snapshots lost during normalization.
// Treat its maps and slices as read-only once loading is complete.
type Metadata struct {
	Configs            map[string][]ConfigMount
	Environment        map[string]types.Mapping
	Networks           map[string][]string // explicitly selected networks, before default injection
	Privileged         map[string]bool     // presence distinguishes explicit false from omission
	Claims             map[string]string
	AllowUnsupported   bool
	Diagnostics        []diagnostic.Diagnostic
	DeviceDeclarations map[string]bool // raw declarations omitted under explicit disabled policy
	LogFiles           map[string][]LogFileSource
	LogRelayRoot       map[string]bool
	LogRelayDisabled   map[string]bool
	LoggingPolicy      map[string]string
	Access             map[string]map[string]any
	Resources          map[string]map[string]any
	WorkloadOverrides  map[string]WorkloadOverride
}

// Bundle pairs a normalized project with the snapshots required for conversion.
type Bundle struct {
	Project  *types.Project
	Metadata Metadata
}
