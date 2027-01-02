package konverter

import (
	"context"
	"errors"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// ErrRequiredStackProfileMissing identifies an absent required stack profile.
var ErrRequiredStackProfileMissing = errors.New("required stack profile is missing")

type SecretReference struct{ Name, Key string }

// Options supplies the explicit inputs supported by labctl.
type Options struct {
	ComposeFile       string
	ConfigFiles       []string
	Environment       []string
	SecretMounts      map[string]SecretReference
	SecretEnvironment map[string]map[string]SecretReference
	ClusterEnvPath    string
	EnvOverlayPath    string
	LoggingPolicy     string
	DependencyPolicy  string
}

type Result struct {
	Manifest      []byte
	Warnings      []string
	resourceCount int
}

// Convert renders manifests without writing any output files.
func Convert(ctx context.Context, options Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	o := defaultOptions()
	o.composeFile = options.ComposeFile
	if o.composeFile == "" {
		return Result{}, errors.New("compose file is required")
	}
	o.configFiles = append([]string(nil), options.ConfigFiles...)
	for _, value := range options.Environment {
		if err := o.env.Set(value); err != nil {
			return Result{}, errors.New("--env requires KEY=VALUE")
		}
	}
	for name, ref := range options.SecretMounts {
		o.secretMappings[name] = projectinput.SecretReference{Name: ref.Name, Key: ref.Key}
	}
	o.clusterEnv, o.envOverlay = options.ClusterEnvPath, options.EnvOverlayPath
	if options.LoggingPolicy != "" {
		o.loggingPolicy = options.LoggingPolicy
	}
	if options.DependencyPolicy != "" {
		o.dependencyPolicy = options.DependencyPolicy
	}
	var injected map[string]map[string]projectinput.SecretReference
	if len(options.SecretEnvironment) > 0 {
		injected = map[string]map[string]projectinput.SecretReference{}
	}
	for service, entries := range options.SecretEnvironment {
		injected[service] = map[string]projectinput.SecretReference{}
		for name, ref := range entries {
			injected[service][name] = projectinput.SecretReference{Name: ref.Name, Key: ref.Key}
		}
	}
	result, err, _ := pipeline(ctx, o, nil, injected)
	return result, err
}
