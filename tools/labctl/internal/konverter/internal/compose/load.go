// Package compose owns Compose loading and all input filesystem access.
package compose

import (
	"context"
	"fmt"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/regularfile"
	"path/filepath"
	"strings"

	"github.com/compose-spec/compose-go/v2/interpolation"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v4"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// Options deliberately does not read the process environment or discover .env files.
type Options struct {
	Filename    string
	Environment map[string]string
	// AllowPodNetworking opts into dropping Docker network attachment/isolation.
	AllowPodNetworking bool
	NetworkPolicy      string
	ClusterEnvPath     string
	// EnvOverlayPath selects .env and .env.<service-key> after all normal files.
	// Its parent is never read. Empty preserves the legacy environment inputs.
	EnvOverlayPath    string
	AllowUnsupported  bool
	SecretMappings    map[string]projectinput.SecretReference
	InitServices      []string
	DependencyPolicy  string
	Devices           devicepolicy.Options
	ConfigFiles       map[string][]ConfigFileReplacement
	SecretEnvironment map[string]map[string]projectinput.SecretReference
	OmitEnvironment   map[string][]string
}

// Load returns a normalized project without its loading metadata.
// Use LoadBundle when conversion requires config snapshots or explicit inputs.
func Load(ctx context.Context, input Options) (*types.Project, error) {
	bundle, err := LoadBundle(ctx, input)
	if err != nil {
		return nil, err
	}
	return bundle.Project, nil
}

// LoadBundle validates explicit inputs and snapshots files before conversion.
// It neither inherits the process environment nor discovers configuration files.
func LoadBundle(ctx context.Context, input Options) (*projectinput.Bundle, error) {
	if err := input.Devices.Validate(); err != nil {
		return nil, err
	}
	filename, err := filepath.Abs(input.Filename)
	if err != nil {
		return nil, err
	}
	content, err := regularfile.Read(filename)
	if err != nil {
		return nil, err
	}
	// Check the small supported surface before compose-go can read includes,
	// extends, env_file or label_file, or filter out profiled services.
	if input.NetworkPolicy != "" && input.NetworkPolicy != "reject" && input.NetworkPolicy != "none" && input.NetworkPolicy != "cilium" {
		return nil, fmt.Errorf("unknown network policy mode")
	}
	metadata := projectinput.Metadata{
		Configs:          map[string][]projectinput.ConfigMount{},
		Environment:      map[string]types.Mapping{},
		Networks:         map[string][]string{},
		Privileged:       map[string]bool{},
		Claims:           map[string]string{},
		AllowUnsupported: input.AllowUnsupported,
	}
	content, err = prepareDeviceDeclarations(content, input.Devices, &metadata)
	if err != nil {
		return nil, err
	}
	if input.AllowUnsupported || len(input.SecretMappings) > 0 {
		model, err := decodeSingle(content)
		if err != nil {
			return nil, err
		}
		if input.AllowUnsupported {
			omitUnsupportedFields(model, &metadata, len(input.InitServices) > 0 || input.DependencyPolicy == "app-retry")
		}
		if err := mapSecretDefinitions(model, input.SecretMappings, &metadata); err != nil {
			return nil, err
		}
		content, err = yaml.Marshal(model)
		if err != nil {
			return nil, err
		}
	}
	content, err = omitRuntimeFields(content, &metadata)
	if err != nil {
		return nil, err
	}
	if err := checkInput(content, input.AllowPodNetworking || input.NetworkPolicy == "none" || input.NetworkPolicy == "cilium"); err != nil {
		return nil, err
	}
	stem := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	var raw map[string]any
	if err := yaml.Unmarshal(content, &raw); err != nil {
		return nil, err
	}
	services, ok := raw["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return nil, fmt.Errorf("Compose services must be a non-empty mapping")
	}
	metadata.Access = map[string]map[string]any{}
	metadata.Resources = map[string]map[string]any{}
	metadata.WorkloadOverrides = map[string]projectinput.WorkloadOverride{}
	metadata.LoggingPolicy = map[string]string{}
	configFiles := map[string][]ConfigFileReplacement{}
	for name, entries := range input.ConfigFiles {
		configFiles[name] = entries
	}
	omissions := map[string][]string{}
	for name, entries := range input.OmitEnvironment {
		omissions[name] = entries
	}
	for name, value := range services {
		service, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("service %s must be a mapping", name)
		}
		extension, err := decodeKubernetesExtension(service, name)
		if err != nil {
			return nil, err
		}
		if extension == nil {
			continue
		}
		if extension.LoggingPolicy != nil {
			if *extension.LoggingPolicy != "reject" && *extension.LoggingPolicy != "cluster" {
				return nil, fmt.Errorf("service %s: loggingPolicy must be reject or cluster", name)
			}
			metadata.LoggingPolicy[name] = *extension.LoggingPolicy
		}
		if extension.ConfigFiles != nil {
			if _, exists := configFiles[name]; exists {
				return nil, fmt.Errorf("service %s: duplicate configFiles declarations", name)
			}
			if len(extension.ConfigFiles) == 0 {
				return nil, fmt.Errorf("service %s: configFiles requires nonempty entries", name)
			}
			configFiles[name] = extension.ConfigFiles
		}
		if extension.OmitEnvironment != nil {
			if _, exists := omissions[name]; exists {
				return nil, fmt.Errorf("service %s: duplicate omitEnvironment declarations", name)
			}
			omissions[name] = extension.OmitEnvironment
		}
		if extension.Access != nil {
			metadata.Access[name] = extension.Access
		}
		if extension.Resources != nil {
			metadata.Resources[name] = extension.Resources
		}
		if extension.Workload != nil {
			metadata.WorkloadOverrides[name] = *extension.Workload
		}
	}
	if err := stripSecretEnvironment(services, input.SecretEnvironment); err != nil {
		return nil, err
	}
	if err := omitEnvironment(services, omissions, &metadata); err != nil {
		return nil, err
	}
	delete(raw, "services")
	// YAML anchors are already materialized in each service. Unused extension
	// templates must not force a service-specific variable into generic scope.
	for key := range raw {
		if strings.HasPrefix(key, "x-") {
			delete(raw, key)
		}
	}
	serviceNames := sortedKeys(services)
	envSnapshot, err := snapshotEnvironment(input.ClusterEnvPath, input.EnvOverlayPath, serviceNames)
	if err != nil {
		return nil, err
	}
	environment, err := envSnapshot.load("", input.Environment)
	if err != nil {
		return nil, err
	}
	environment["COMPOSE_PROJECT_NAME"] = loader.NormalizeProjectName(stem)
	interpolate := func(model map[string]any, env types.Mapping) (map[string]any, error) {
		details := types.ConfigDetails{Environment: env}
		opts := loader.ToOptions(&details, nil)
		return interpolation.Interpolate(model, *opts.Interpolate)
	}
	raw, err = interpolate(raw, environment)
	if err != nil {
		return nil, err
	}
	if name, ok := raw["name"].(string); ok && name != "" {
		environment["COMPOSE_PROJECT_NAME"] = loader.NormalizeProjectName(name)
	}
	processed := map[string]any{}
	embeddedLogging := applicationLogging{Version: 1, Services: map[string]applicationLogService{}}
	for _, name := range sortedKeys(services) {
		if !serviceIdentifier.MatchString(name) {
			return nil, fmt.Errorf("invalid Compose service identifier")
		}
		env, err := envSnapshot.load(name, input.Environment)
		if err != nil {
			return nil, err
		}
		metadata.Environment[name] = env
		env["COMPOSE_PROJECT_NAME"] = environment["COMPOSE_PROJECT_NAME"]
		var interpolatedPrivileged *bool
		if original, ok := services[name].(map[string]any); ok {
			if expression, ok := original["privileged"].(string); ok {
				result, err := interpolate(map[string]any{"value": expression}, env)
				if err != nil {
					return nil, err
				}
				value, ok := result["value"].(string)
				if !ok || (value != "true" && value != "false") {
					return nil, fmt.Errorf("service %s: interpolated privileged must resolve to true or false", name)
				}
				resolved := value == "true"
				interpolatedPrivileged = &resolved
			}
		}
		model, err := interpolate(map[string]any{"services": map[string]any{name: services[name]}}, env)
		if err != nil {
			return nil, err
		}
		serviceMap := model["services"].(map[string]any)
		service, ok := serviceMap[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("service %s must be a mapping", name)
		}
		logging, err := extractKonverterExtension(service, name)
		if err != nil {
			return nil, err
		}
		if logging != nil {
			embeddedLogging.Services[name] = *logging
		}
		resolveBareEnvironment(service, env)
		if err := checkPullPolicy(service["pull_policy"], name, false); err != nil {
			return nil, err
		}
		if err := checkNetworkMode(service["network_mode"], name, false); err != nil {
			return nil, err
		}
		if service["network_mode"] == "none" && input.NetworkPolicy != "cilium" {
			return nil, fmt.Errorf("services.%s.network_mode: none requires --network-policy=cilium", name)
		}
		if err := checkSecurityOptions(service["security_opt"], name, false); err != nil {
			return nil, err
		}
		if err := checkTmpfs(service["tmpfs"], name, false); err != nil {
			return nil, err
		}
		if err := checkLongTmpfs(service, name, false); err != nil {
			return nil, err
		}
		if interpolatedPrivileged != nil {
			service["privileged"] = *interpolatedPrivileged
		}
		if v, ok := service["privileged"].(bool); ok {
			metadata.Privileged[name] = v
		}
		switch networks := service["networks"].(type) {
		case []any:
			for _, network := range networks {
				if n, ok := network.(string); ok {
					metadata.Networks[name] = append(metadata.Networks[name], n)
				}
			}
		case map[string]any:
			metadata.Networks[name] = sortedKeys(networks)
		}
		if err := checkDuplicatePorts(service["ports"]); err != nil {
			return nil, fmt.Errorf("service %s: %w", name, err)
		}
		if err := normalizeServiceMounts(raw, service, name); err != nil {
			return nil, err
		}
		processed[name] = service
	}
	networkDefinitions, _ := raw["networks"].(map[string]any)
	if networkDefinitions == nil {
		networkDefinitions = map[string]any{}
	}
	for _, name := range sortedKeys(processed) {
		for _, network := range metadata.Networks[name] {
			if _, exists := networkDefinitions[network]; !exists {
				networkDefinitions[network] = map[string]any{"external": true}
				metadata.Diagnostics = append(metadata.Diagnostics, diagnostic.Diagnostic{Code: "undefined-network", Path: "services." + name + ".networks", Message: "undeclared network is treated as external membership"})
			}
		}
	}
	if len(networkDefinitions) > 0 {
		raw["networks"] = networkDefinitions
	}
	raw["services"] = processed
	definitions, _ := raw["volumes"].(map[string]any)
	for name, value := range definitions {
		claim := name
		if definition, ok := value.(map[string]any); ok {
			if n, ok := definition["name"].(string); ok {
				claim = n
			}
		}
		metadata.Claims[name] = claim
	}
	// Feed an already-interpolated model to compose-go once; no double expansion
	// of escaped dollars, and no ambient env/dotenv reads inside the loader.
	content, err = yaml.Marshal(raw)
	if err != nil {
		return nil, err
	}
	project, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir:  filepath.Dir(filename),
		ConfigFiles: []types.ConfigFile{{Filename: filename, Content: content}},
		Environment: environment,
	}, func(o *loader.Options) {
		o.SetProjectName(loader.NormalizeProjectName(stem), false)
		o.SkipResolveEnvironment = true
		o.SkipResolveLabels = true
		o.SkipInterpolation = true
		o.ResolvePaths = false // node binds and lexical config aliases are not converter paths
	})
	if err != nil {
		return nil, err
	}
	for _, name := range project.ServiceNames() {
		service := project.Services[name]
		if err := projectinput.ValidateHostNetworkAcknowledgement(name, service.NetworkMode, service.Labels); err != nil {
			return nil, err
		}
		if _, err := input.Devices.PlanService(name, service, metadata.DeviceDeclarations[name]); err != nil {
			return nil, err
		}
	}
	if err := snapshotConfigs(project, &metadata); err != nil {
		return nil, err
	}
	if err := snapshotConfigReplacements(project.WorkingDir, configFiles, &metadata); err != nil {
		return nil, err
	}
	if len(embeddedLogging.Services) != 0 {
		if err := applyApplicationLogging(embeddedLogging, &metadata); err != nil {
			return nil, err
		}
	}
	for _, name := range project.ServiceNames() {
		service := project.Services[name]
		service.Environment = service.Environment.Resolve(func(key string) (string, bool) {
			value, ok := metadata.Environment[name][key]
			return value, ok
		})
		project.Services[name] = service
	}
	return &projectinput.Bundle{Project: project, Metadata: metadata}, nil
}
