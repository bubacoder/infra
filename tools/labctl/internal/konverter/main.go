package konverter

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v4"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/conversion"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/manifest"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
)

func Main() { os.Exit(run(context.Background(), os.Args[1:], os.Stderr)) }

func run(ctx context.Context, args []string, stderr io.Writer) int {
	options := defaultOptions()
	flags := options.flags(stderr)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if options.composeFile == "" || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "Error: --compose FILE is required; positional arguments are not supported")
		return 2
	}
	if options.outputFile == "" {
		options.outputFile = defaultOutputPath(options.composeFile)
	}
	explicit := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	result, err, code := pipeline(ctx, options, explicit, nil)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return code
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(stderr, "Warning:", warning)
	}
	if err := manifest.WriteAtomic(options.outputFile, result.Manifest); err != nil {
		fmt.Fprintln(stderr, "Error: write output:", err)
		return 2
	}
	if options.verbose {
		fmt.Fprintf(stderr, "Wrote %d resources to %s\n", result.resourceCount, options.outputFile)
	}
	return 0
}

func pipeline(ctx context.Context, options cliOptions, explicit map[string]bool, injected map[string]map[string]projectinput.SecretReference) (Result, error, int) {
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	var stackProfile *stackProfileOptions
	var homepageDiscovery bool
	var storageOptions conversion.StorageOptions
	var nfsInventory *storageinventory.Inventory
	var nfsInventoryPath string
	var namespace, namespaceRoot string
	var workloadOverrides map[string]conversion.WorkloadOverride
	var ingressFrom map[string]map[string]string
	var requireForwardAuth map[string]string
	var loadBalancerOptions conversion.LoadBalancerOptions
	var deviceOptions devicepolicy.Options
	var configSecretEnvironment map[string]map[string]projectinput.SecretReference
	if len(options.configFiles) > 0 {
		config, err := loadCLIConfigs(options.configFiles)
		if err != nil {
			return Result{}, err, errorCode(err)
		}
		storageOptions = config.Storage
		stackProfile = config.StackProfile
		configSecretEnvironment = config.SecretEnvironment
		homepageDiscovery = config.HomepageDiscovery
		workloadOverrides = config.WorkloadOverrides
		ingressFrom = config.IngressFrom
		requireForwardAuth = config.RequireForwardAuth
		if config.Namespace != nil {
			namespace = *config.Namespace
		}
		if config.NamespaceRoot != nil {
			namespaceRoot = *config.NamespaceRoot
		}
		if config.NFSInventory != nil {
			nfsInventoryPath = *config.NFSInventory
			inventory, err := loadNFSInventory(nfsInventoryPath)
			if err != nil {
				return Result{}, err, errorCode(err)
			}
			nfsInventory = &inventory
		}
		loadBalancerOptions = config.LoadBalancer
		deviceOptions = config.Devices
		options.applyConfig(config, explicit)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	if err := options.validatePolicies(); err != nil {
		return Result{}, err, 2
	}
	deviceOptions.Policy = options.devicePolicy
	// Avoid overwriting input via identical paths, hard links or symlinks.
	inputInfo, err := os.Stat(options.composeFile)
	if err != nil {
		return Result{}, err, errorCode(err)
	}
	if !inputInfo.Mode().IsRegular() {
		return Result{}, fmt.Errorf("Compose input must be a regular file"), 2
	}
	if options.outputFile != "" {
		if outputInfo, err := os.Stat(options.outputFile); err == nil && os.SameFile(inputInfo, outputInfo) {
			return Result{}, fmt.Errorf("output must not overwrite the Compose input"), 1
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	profile, profileInputs, err := loadStackProfile(options.composeFile, stackProfile)
	if err != nil {
		return Result{}, err, errorCode(err)
	}
	inputPaths := append(append([]string{}, options.configFiles...), nfsInventoryPath)
	if profile == nil {
		profile = &loadedStackProfile{}
	}
	if injected != nil {
		if configSecretEnvironment != nil {
			return Result{}, fmt.Errorf("secretEnvironment must not be declared in both config and injected options"), 1
		}
		configSecretEnvironment = injected
	}
	if len(configSecretEnvironment) > 0 {
		if len(profile.SecretEnvironment) > 0 {
			return Result{}, fmt.Errorf("secretEnvironment must not be declared in both config and stack profile"), 1
		}
		profile.SecretEnvironment = configSecretEnvironment
	}
	inputPaths = append(inputPaths, profileInputs...)
	for _, inputPath := range inputPaths {
		if inputPath == "" {
			continue
		}
		if pathsAlias(inputPath, options.outputFile) {
			return Result{}, fmt.Errorf("output must not overwrite a configuration input"), 1
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	bundle, err := compose.LoadBundle(ctx, compose.Options{
		ConfigFiles:       profile.ConfigFiles,
		SecretEnvironment: profile.SecretEnvironment,
		OmitEnvironment:   profile.OmitEnvironment,
		Filename:          options.composeFile,
		Environment:       options.env,
		NetworkPolicy:     options.networkPolicy,
		ClusterEnvPath:    options.clusterEnv,
		EnvOverlayPath:    options.envOverlay,
		AllowUnsupported:  options.allowUnsupported,
		SecretMappings:    options.secretMappings,
		InitServices:      options.initServices,
		DependencyPolicy:  options.dependencyPolicy,
		Devices:           deviceOptions,
	})
	if err != nil {
		return Result{}, err, errorCode(err)
	}
	if profile.Access == nil {
		profile.Access = map[string]conversion.ServiceAccess{}
	}
	for name, value := range bundle.Metadata.Access {
		if _, exists := profile.Access[name]; exists {
			return Result{}, fmt.Errorf("service %s: duplicate access declarations", name), 1
		}
		data, err := yaml.Marshal(value)
		if err != nil {
			return Result{}, err, 1
		}
		var access conversion.ServiceAccess
		if err := decodeProfile(data, &access); err != nil {
			return Result{}, err, 1
		}
		if err := conversion.ValidateServiceAccess(access); err != nil {
			return Result{}, err, 1
		}
		profile.Access[name] = access
	}
	if profile.Resources == nil {
		profile.Resources = map[string]conversion.ServiceResources{}
	}
	for name, value := range bundle.Metadata.Resources {
		if _, exists := profile.Resources[name]; exists {
			return Result{}, fmt.Errorf("service %s: duplicate resources declarations", name), 1
		}
		data, err := yaml.Marshal(value)
		if err != nil {
			return Result{}, err, 1
		}
		var resources conversion.ServiceResources
		if err := decodeProfile(data, &resources); err != nil {
			return Result{}, err, 1
		}
		profile.Resources[name] = resources
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	for _, mounts := range bundle.Metadata.Configs {
		for _, mount := range mounts {
			for _, file := range mount.Files {
				for _, source := range []string{file.Identity, file.ReplacementSource} {
					if pathsAlias(source, options.outputFile) {
						return Result{}, fmt.Errorf("output must not overwrite a snapshotted configuration input"), 1
					}
				}
			}
		}
	}
	if namespace == "" && namespaceRoot != "" {
		namespace, err = namespaceFromComposePath(namespaceRoot, options.composeFile, bundle.Project.Name)
		if err != nil {
			return Result{}, err, errorCode(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	result, err := conversion.ConvertWithOptions(bundle.Project, conversion.Options{
		HomepageDiscovery:            homepageDiscovery,
		Access:                       profile.Access,
		Resources:                    profile.Resources,
		SecretEnvironment:            profile.SecretEnvironment,
		LoadBalancer:                 loadBalancerOptions,
		PublishMode:                  options.publishMode,
		Storage:                      storageOptions,
		NFSInventory:                 nfsInventory,
		Namespace:                    namespace,
		WorkloadOverrides:            workloadOverrides,
		IngressFrom:                  ingressFrom,
		RequireForwardAuth:           requireForwardAuth,
		NetworkPolicy:                options.networkPolicy,
		Input:                        &bundle.Metadata,
		AllowUnsupported:             options.allowUnsupported,
		SecretMappings:               options.secretMappings,
		InitServices:                 options.initServices,
		DependencyPolicy:             options.dependencyPolicy,
		LoggingPolicy:                options.loggingPolicy,
		RecreateServices:             options.recreateServices,
		AutomountServiceAccountToken: options.automountToken,
		TraefikNamespace:             options.traefikNamespace,
		TraefikPodSelector:           options.traefikSelector,
		Devices:                      deviceOptions,
	})
	if err != nil {
		return Result{}, err, errorCode(err)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	var warnings []string
	for _, diagnostic := range result.Diagnostics {
		warnings = append(warnings, fmt.Sprint(diagnostic))
	}
	content, err := manifest.Encode(result.Objects)
	if err != nil {
		return Result{}, err, errorCode(err)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err, 1
	}
	return Result{Manifest: content, Warnings: warnings, resourceCount: len(result.Objects)}, nil, 0
}

func errorCode(err error) int {
	var pathError *os.PathError
	if errors.As(err, &pathError) {
		return 2
	}
	return 1
}
