package labctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target/ownership settings cannot vary by entry. Conversion settings are the
// same bounded inputs supported by KubernetesService, never arbitrary flags.
type kubernetesSettings struct {
	ConverterConfig  string                         `yaml:"converterConfig"`
	ClusterEnvPath   string                         `yaml:"clusterEnvPath"`
	EnvOverlayPath   string                         `yaml:"envOverlayPath"`
	LoggingPolicy    string                         `yaml:"loggingPolicy"`
	DependencyPolicy string                         `yaml:"dependencyPolicy"`
	Environment      map[string]string              `yaml:"environment"`
	Secrets          map[string]secretFileReference `yaml:"secrets"`
	HelperSecrets    map[string]secretFileReference `yaml:"helperSecrets"`
	RetireSecretKeys map[string][]string            `yaml:"retireSecretKeys"`
}

type secretFileReference struct {
	File          string `yaml:"file"`
	Path          string `yaml:"path,omitempty"`
	ComposeSecret string `yaml:"composeSecret,omitempty"`
}

func (ref secretFileReference) source() string {
	if ref.Path != "" {
		return ref.Path
	}
	return ref.File
}

func (ref secretFileReference) valid() bool {
	if ref.File != "" && ref.Path != "" || ref.Path != "" && ref.ComposeSecret == "" {
		return false
	}
	source := ref.source()
	return source != "" && !strings.ContainsAny(source, "\x00\r\n")
}

type secretReference struct {
	Name string `yaml:"name"`
	Key  string `yaml:"key"`
}

type kubernetesServicesConfig struct {
	Backend    string                               `yaml:"backend"`
	Version    int                                  `yaml:"version"`
	Kubernetes *kubernetesTarget                    `yaml:"kubernetes"`
	Defaults   kubernetesSettings                   `yaml:"defaults"`
	Services   []map[string]kubernetesServiceConfig `yaml:"services"`
}

type kubernetesTarget struct {
	Kubeconfig string `yaml:"kubeconfig"`
	Context    string `yaml:"context"`
	StateDir   string `yaml:"stateDir"`
}

func resolveConfiguredTarget(filename string, configured *kubernetesTarget, target KubernetesOptions) (KubernetesOptions, error) {
	if configured == nil {
		return target, nil
	}
	resolve := func(path, base string) (string, error) {
		if path == "~" || strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", errors.New("cannot resolve Kubernetes target home")
			}
			if path == "~" {
				path = home
			} else {
				path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
			}
		} else if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		return filepath.Abs(path)
	}
	base := filepath.Dir(filename)
	kubeconfig, err := resolve(configured.Kubeconfig, base)
	if err != nil {
		return target, err
	}
	stateDir, err := resolve(configured.StateDir, base)
	if err != nil {
		return target, err
	}
	for _, field := range []struct {
		name string
		flag string
		want string
		path bool
	}{
		{"kubeconfig", target.Kubeconfig, kubeconfig, true},
		{"context", target.Context, configured.Context, false},
		{"state-dir", target.StateDir, stateDir, true},
	} {
		if field.flag == "" {
			continue
		}
		got := field.flag
		if field.path {
			got, err = resolve(got, ".")
			if err != nil {
				return target, err
			}
		}
		if got != field.want {
			return target, fmt.Errorf("--%s conflicts with kubernetes target in services configuration", field.name)
		}
	}
	target.Kubeconfig, target.Context, target.StateDir = kubeconfig, configured.Context, stateDir
	return target, nil
}

type kubernetesServiceConfig struct {
	State    string             `yaml:"state"`
	Note     string             `yaml:"note"`
	Settings kubernetesSettings `yaml:",inline"`
}

type kubernetesConfigEntry struct {
	stack, operation string
	options          KubernetesOptions
}

var interpolationKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var secretNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
var secretKeyPattern = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

func (s kubernetesSettings) validate() error {
	for _, path := range []string{s.ConverterConfig, s.ClusterEnvPath, s.EnvOverlayPath} {
		if strings.ContainsAny(path, "\x00\r\n") {
			return errors.New("invalid Kubernetes conversion input path")
		}
	}
	if s.LoggingPolicy != "" && s.LoggingPolicy != "reject" && s.LoggingPolicy != "cluster" {
		return errors.New("loggingPolicy must be reject or cluster")
	}
	if s.DependencyPolicy != "" && s.DependencyPolicy != "reject" && s.DependencyPolicy != "app-retry" {
		return errors.New("dependencyPolicy must be reject or app-retry")
	}
	for key, value := range s.Environment {
		if !interpolationKey.MatchString(key) || strings.ContainsRune(value, '\x00') {
			return errors.New("invalid Kubernetes interpolation environment")
		}
	}
	for key, ref := range s.Secrets {
		if !interpolationKey.MatchString(key) || len(key) > 253 || !ref.valid() {
			return errors.New("invalid secret file reference")
		}
		if ref.ComposeSecret != "" && !validSecretName(ref.ComposeSecret) {
			return errors.New("invalid Compose secret name")
		}
	}
	for key, ref := range s.HelperSecrets {
		if !interpolationKey.MatchString(key) || !ref.valid() || ref.Path != "" || ref.ComposeSecret != "" {
			return errors.New("invalid helper secret file reference")
		}
		if _, exists := s.Secrets[key]; exists {
			return errors.New("helper secret conflicts with workload secret")
		}
	}
	for service, keys := range s.RetireSecretKeys {
		if !validSecretName(service+"-credentials") || strings.Contains(service, ".") || len(keys) == 0 {
			return errors.New("invalid Secret key retirement")
		}
		seen := map[string]bool{}
		for _, key := range keys {
			if !secretKeyPattern.MatchString(key) || len(key) > 253 || seen[key] {
				return errors.New("invalid Secret key retirement")
			}
			seen[key] = true
		}
	}
	return nil
}

func resolveKubernetesSettings(dir string, defaults, stack kubernetesSettings, target KubernetesOptions) KubernetesOptions {
	resolve := func(path string) string {
		if path == "" || filepath.IsAbs(path) || path == "~" || strings.HasPrefix(path, "~/") {
			return path
		}
		return filepath.Join(dir, path)
	}
	target.ConverterConfigs = nil
	for _, path := range []string{defaults.ConverterConfig, stack.ConverterConfig} {
		if path != "" {
			target.ConverterConfigs = append(target.ConverterConfigs, resolve(path))
		}
	}
	selectValue := func(common, specific string) string {
		if specific != "" {
			return specific
		}
		return common
	}
	target.ClusterEnvPath = resolve(selectValue(defaults.ClusterEnvPath, stack.ClusterEnvPath))
	target.EnvOverlayPath = resolve(selectValue(defaults.EnvOverlayPath, stack.EnvOverlayPath))
	target.LoggingPolicy = selectValue(defaults.LoggingPolicy, stack.LoggingPolicy)
	target.DependencyPolicy = selectValue(defaults.DependencyPolicy, stack.DependencyPolicy)
	environment := map[string]string{}
	for k, v := range defaults.Environment {
		environment[k] = v
	}
	for k, v := range stack.Environment {
		environment[k] = v
	}
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	target.Environment = nil
	for _, key := range keys {
		target.Environment = append(target.Environment, key+"="+environment[key])
	}
	target.SecretFiles = map[string]map[string]string{}
	target.SecretEnvironment = map[string]map[string]secretReference{}
	target.SecretMounts = map[string]secretReference{}
	target.RetireSecretKeys = map[string][]string{}
	for _, src := range []map[string][]string{defaults.RetireSecretKeys, stack.RetireSecretKeys} {
		for service, keys := range src {
			target.RetireSecretKeys[service+"-credentials"] = slices.Clone(keys)
		}
	}
	return target
}

// Expand only declared non-secret manifest values after per-stack overrides.
func expandKubernetesEnvironment(options *KubernetesOptions, defaults, stack kubernetesSettings) error {
	values := map[string]string{}
	for _, source := range []map[string]string{defaults.Environment, stack.Environment} {
		for key, value := range source {
			values[key] = value
		}
	}
	secrets := map[string]secretFileReference{}
	for _, source := range []map[string]secretFileReference{defaults.Secrets, stack.Secrets, defaults.HelperSecrets, stack.HelperSecrets} {
		for key, ref := range source {
			secrets[key] = ref
		}
	}
	expanded, err := expandManifestEnvironment(values, secrets, "Kubernetes", true)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(expanded))
	for key := range expanded {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	options.Environment = nil
	for _, key := range keys {
		options.Environment = append(options.Environment, key+"="+expanded[key])
	}
	return nil
}

// Match raw Compose environment references before interpolation so secret
// values are never needed to discover their intended consumers.
func resolveComposeSecrets(path, dir string, defaults, stack map[string]secretFileReference, target *KubernetesOptions) error {
	secrets := map[string]secretFileReference{}
	for _, source := range []map[string]secretFileReference{defaults, stack} {
		for key, ref := range source {
			secrets[key] = ref
		}
	}
	if len(secrets) == 0 {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return errors.New("cannot inspect Compose secret consumers")
	}
	var raw struct {
		Secrets  map[string]any `yaml:"secrets"`
		Services map[string]struct {
			Environment any   `yaml:"environment"`
			Secrets     []any `yaml:"secrets"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &raw); err != nil {
		return errors.New("cannot inspect Compose secret consumers")
	}
	for key, ref := range secrets {
		if ref.ComposeSecret != "" {
			if _, ok := raw.Secrets[ref.ComposeSecret]; !ok {
				return errors.New("file secret must reference a declared Compose secret")
			}
			used := false
			for _, service := range raw.Services {
				for _, item := range service.Secrets {
					switch item := item.(type) {
					case string:
						used = used || item == ref.ComposeSecret
					case map[string]any:
						used = used || item["source"] == ref.ComposeSecret
					}
				}
			}
			if !used {
				return errors.New("file secret has no Compose consumer")
			}
			if target.SecretMounts == nil {
				target.SecretMounts = map[string]secretReference{}
			}
			if _, exists := target.SecretMounts[ref.ComposeSecret]; exists {
				return errors.New("duplicate Compose file secret mapping")
			}
			name := ref.ComposeSecret + "-credentials"
			file := ref.source()
			if !filepath.IsAbs(file) && file != "~" && !strings.HasPrefix(file, "~/") {
				base, err := filepath.EvalSymlinks(dir)
				if err != nil {
					return errors.New("cannot resolve Kubernetes configuration directory")
				}
				file = filepath.Join(base, file)
			}
			if target.SecretFiles[name] == nil {
				target.SecretFiles[name] = map[string]string{}
			}
			if _, exists := target.SecretFiles[name]["value"]; exists {
				return errors.New("file secret conflicts with a Compose environment key")
			}
			target.SecretFiles[name]["value"] = file
			target.SecretMounts[ref.ComposeSecret] = secretReference{Name: name, Key: "value"}
			continue
		}
		type consumer struct{ service, variable string }
		var direct, interpolated []consumer
		compositeReference := false
		expression := regexp.MustCompile(`^\$\{` + regexp.QuoteMeta(key) + `((:-|:\?|-|\?)[^$}]*)?\}$`)
		for service, spec := range raw.Services {
			inspect := func(name string, value any) {
				if name == key {
					direct = append(direct, consumer{service, name})
				}
				if text, ok := value.(string); ok {
					if expression.MatchString(text) {
						interpolated = append(interpolated, consumer{service, name})
					} else if containsComposeVariableReference(text, key) {
						compositeReference = true
					}
				}
			}
			switch env := spec.Environment.(type) {
			case map[string]any:
				for name, value := range env {
					inspect(name, value)
				}
			case []any:
				for _, item := range env {
					value, ok := item.(string)
					if !ok {
						return errors.New("invalid Compose environment declaration")
					}
					name, assignment, found := strings.Cut(value, "=")
					if found {
						inspect(name, assignment)
					} else {
						inspect(name, nil)
					}
				}
			case nil:
			default:
				return errors.New("invalid Compose environment declaration")
			}
		}
		if compositeReference {
			return fmt.Errorf("secret %s cannot be used in a composite Compose environment expression", key)
		}
		matches := interpolated
		if len(matches) == 0 {
			matches = direct
			if len(matches) != 1 {
				return fmt.Errorf("secret %s must match a Compose input or exactly one environment key", key)
			}
		}
		file := ref.File
		if !filepath.IsAbs(file) && file != "~" && !strings.HasPrefix(file, "~/") {
			base, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return errors.New("cannot resolve Kubernetes configuration directory")
			}
			file = filepath.Join(base, file)
		}
		for _, match := range matches {
			name := match.service + "-credentials"
			if !validSecretName(name) || strings.Contains(match.service, ".") {
				return fmt.Errorf("secret %s has an invalid Compose service consumer", key)
			}
			if target.SecretFiles[name] == nil {
				target.SecretFiles[name] = map[string]string{}
			}
			if target.SecretEnvironment[match.service] == nil {
				target.SecretEnvironment[match.service] = map[string]secretReference{}
			}
			if _, exists := target.SecretFiles[name][match.variable]; exists {
				return errors.New("Compose environment key conflicts with a file secret")
			}
			target.SecretFiles[name][match.variable] = file
			target.SecretEnvironment[match.service][match.variable] = secretReference{Name: name, Key: match.variable}
		}
	}
	return nil
}

func containsComposeVariableReference(value, key string) bool {
	for offset := 0; offset < len(value); {
		relative := strings.Index(value[offset:], "${")
		if relative < 0 {
			return false
		}
		start := offset + relative
		precedingDollars := 0
		for i := start - 1; i >= 0 && value[i] == '$'; i-- {
			precedingDollars++
		}
		if precedingDollars%2 == 1 {
			offset = start + 2
			continue
		}
		expression := value[start+2:]
		if end := strings.IndexByte(expression, '}'); end >= 0 {
			expression = expression[:end]
		}
		name := expression
		if modifier := strings.IndexAny(name, ":-?+"); modifier >= 0 {
			name = name[:modifier]
		}
		if name == key {
			return true
		}
		// Continue inside the expression too: Compose allows nested variables,
		// and a secret reference can be hidden in another variable's fallback.
		offset = start + 2
	}
	return false
}

func conversionInputsSpecified(o KubernetesOptions) bool {
	return len(o.ConverterConfigs) > 0 || o.ClusterEnvPath != "" || o.EnvOverlayPath != "" ||
		o.LoggingPolicy != "" || o.DependencyPolicy != "" || len(o.Environment) > 0 || len(o.SecretFiles) > 0 || len(o.SecretEnvironment) > 0 || len(o.SecretMounts) > 0 || len(o.RetireSecretKeys) > 0
}

// loadKubernetesConfig validates the complete list and up-input existence before
// invoking any converter or cluster command. Conversion/API errors remain
// per-stack operations, not a cross-stack transaction.
func (c *Controller) loadKubernetesConfig(filename, mode string, target KubernetesOptions) ([]kubernetesConfigEntry, error) {
	return c.loadKubernetesConfigSelection(filename, mode, target, "")
}

func (c *Controller) loadKubernetesConfigSelection(filename, mode string, target KubernetesOptions, selectedStack string) ([]kubernetesConfigEntry, error) {
	if filename == "" {
		return nil, errors.New("Kubernetes config apply requires explicit --config")
	}
	if conversionInputsSpecified(target) {
		return nil, errors.New("Kubernetes config apply takes conversion inputs from defaults and per-stack settings")
	}
	if mode != "" && mode != "up" && mode != "down" {
		return nil, errors.New("Kubernetes --mode supports only up and down")
	}
	filename, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	config, err := loadKubernetesManifest(filename)
	if err != nil {
		return nil, err
	}
	target, err = resolveConfiguredTarget(filename, config.Kubernetes, target)
	if err != nil {
		return nil, err
	}
	if target.Context == "" || target.Kubeconfig == "" || target.StateDir == "" {
		return nil, errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
	}
	var entries []kubernetesConfigEntry
	for _, entry := range config.Services {
		for stack, service := range entry {
			operation := strings.ToLower(service.State)
			if operation == "" {
				operation = "up"
			}
			// Validate the full structure, but never open unrelated inputs.
			if selectedStack != "" && stack != selectedStack {
				continue
			}
			if mode != "" {
				operation = mode
			}
			options := resolveKubernetesSettings(filepath.Dir(filename), config.Defaults, service.Settings, target)
			if operation == "up" {
				if err := expandKubernetesEnvironment(&options, config.Defaults, service.Settings); err != nil {
					return nil, fmt.Errorf("%s: %w", stack, err)
				}
				if err := expandKubernetesInputPaths(&options); err != nil {
					return nil, err
				}
				if err := c.validateKubernetesConfigInputs(stack, options); err != nil {
					return nil, fmt.Errorf("%s: %w", stack, err)
				}
				category, name, _ := splitStack(stack)
				compose := filepath.Join(c.DockerStacks, category, name, name+".yaml")
				if err := resolveComposeSecrets(compose, filepath.Dir(filename), config.Defaults.Secrets, service.Settings.Secrets, &options); err != nil {
					return nil, fmt.Errorf("%s: %w", stack, err)
				}
				for _, keys := range options.SecretFiles {
					total := 0
					for _, path := range keys {
						value, err := readSecretFile(path, ".")
						if err != nil {
							return nil, fmt.Errorf("%s: invalid or unsafe secret file", stack)
						}
						total += len(value)
					}
					if total > maxSecretFileBytes {
						return nil, fmt.Errorf("%s: Secret exceeds size limit", stack)
					}
				}
			}
			entries = append(entries, kubernetesConfigEntry{stack: stack, operation: operation, options: options})
		}
	}
	if selectedStack != "" && len(entries) == 0 {
		return nil, errors.New("stack is not registered in selected services configuration")
	}
	return entries, nil
}

func expandKubernetesInputPaths(options *KubernetesOptions) error {
	expand := func(path string) (string, error) {
		if path != "~" && !strings.HasPrefix(path, "~/") {
			return path, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("cannot resolve conversion input home")
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~/")), nil
	}
	for i, path := range options.ConverterConfigs {
		value, err := expand(path)
		if err != nil {
			return err
		}
		options.ConverterConfigs[i] = value
	}
	for _, path := range []*string{&options.ClusterEnvPath, &options.EnvOverlayPath} {
		value, err := expand(*path)
		if err != nil {
			return err
		}
		*path = value
	}
	return nil
}

// ValidateKubernetesConfig checks structure only: no conversion inputs, secret
// files, receipts or cluster are accessed.
func ValidateKubernetesConfig(filename string) error {
	_, err := loadKubernetesManifest(filename)
	return err
}

func loadKubernetesManifest(filename string) (kubernetesServicesConfig, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return kubernetesServicesConfig{}, errors.New("cannot read Kubernetes services configuration")
	}
	return parseKubernetesManifest(data)
}

func parseKubernetesManifest(data []byte) (kubernetesServicesConfig, error) {
	var config kubernetesServicesConfig
	if err := decodeServicesYAML(data, &config); err != nil {
		return config, err
	}
	if err := validateConfigBackend(config.Backend, "kubernetes"); err != nil {
		return config, err
	}
	if config.Version != 1 || len(config.Services) == 0 {
		return config, errors.New("Kubernetes services configuration requires version: 1 and a nonempty services list")
	}
	if config.Kubernetes != nil {
		k := config.Kubernetes
		for _, v := range []string{k.Kubeconfig, k.Context, k.StateDir} {
			if strings.TrimSpace(v) == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "\x00\r\n") {
				return config, errors.New("kubernetes requires nonempty kubeconfig, context and stateDir")
			}
		}
	}
	if err := validateStackEntries(config.Services); err != nil {
		return config, err
	}
	if err := config.Defaults.validate(); err != nil {
		return config, err
	}
	for _, entry := range config.Services {
		for stack, service := range entry {
			state := strings.ToLower(service.State)
			if state != "" && state != "up" && state != "down" {
				return config, fmt.Errorf("%s: Kubernetes supports only up and down", stack)
			}
			if err := service.Settings.validate(); err != nil {
				return config, err
			}
		}
	}
	return config, nil
}

func (c *Controller) validateKubernetesConfigInputs(stack string, options KubernetesOptions) error {
	category, service, _ := splitStack(stack)
	files := append([]string{filepath.Join(c.DockerStacks, category, service, service+".yaml")}, options.ConverterConfigs...)
	seen := map[string]bool{}
	for _, path := range files {
		path = filepath.Clean(path)
		if seen[path] {
			return errors.New("duplicate conversion input path")
		}
		seen[path] = true
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("inspect conversion input: %w", err)
		}
		if !info.Mode().IsRegular() {
			return errors.New("conversion inputs must be regular files")
		}
	}
	for _, path := range []string{options.ClusterEnvPath, options.EnvOverlayPath} {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("inspect conversion environment directory: %w", err)
		}
		if !info.IsDir() {
			return errors.New("conversion environment paths must be directories")
		}
	}
	return nil
}

// ApplyKubernetesConfig preserves each stack's existing lock, receipt, identity,
// preflight checks. Omitted stacks are never stopped or pruned.
func (c *Controller) ApplyKubernetesConfig(ctx context.Context, commands Commands, filename, mode string, target KubernetesOptions) error {
	entries, err := c.loadKubernetesConfig(filename, mode, target)
	if err != nil {
		return err
	}
	target.Kubeconfig, target.Context, target.StateDir = entries[0].options.Kubeconfig, entries[0].options.Context, entries[0].options.StateDir
	fmt.Fprintf(c.Out, "Applying Kubernetes configuration: %d stacks in file order (not transactional)\n", len(entries))
	completed := []string{}
	if err := ctx.Err(); err != nil {
		return kubernetesBatchNotStarted(entries, 0, completed, err)
	}
	// Each service still takes its own lock and checks its receipt. Give those
	// operations one private snapshot rather than re-reading the original target.
	if err := os.MkdirAll(target.StateDir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(target.StateDir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("--state-dir must be a real private directory (mode 0700)")
	}
	b := &kubernetesBackend{controller: c, commands: commands, options: target}
	snapshot, err := b.pinTarget(ctx)
	if err != nil {
		return fmt.Errorf("pin Kubernetes batch target: %w", err)
	}
	defer os.Remove(snapshot)
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return kubernetesBatchNotStarted(entries, i, completed, err)
		}
		fmt.Fprintf(c.Out, "[%d/%d] %s %s\n", i+1, len(entries), entry.operation, entry.stack)
		entry.options.Kubeconfig = snapshot
		if err := c.KubernetesService(ctx, commands, entry.operation, entry.stack, entry.options); err != nil {
			return kubernetesBatchError(entries, i, completed, err)
		}
		completed = append(completed, entry.stack)
	}
	fmt.Fprintf(c.Out, "Completed %d Kubernetes stack operations (readiness not awaited)\n", len(completed))
	return nil
}

func kubernetesBatchNotStarted(entries []kubernetesConfigEntry, current int, completed []string, cause error) error {
	pending := make([]string, 0, len(entries)-current)
	for _, entry := range entries[current:] {
		pending = append(pending, entry.stack)
	}
	done := "(none)"
	if len(completed) > 0 {
		done = strings.Join(completed, ", ")
	}
	return fmt.Errorf("Kubernetes batch canceled before %s %s; completed: %s; not started: %s: %w",
		entries[current].operation, entries[current].stack, done, strings.Join(pending, ", "), cause)
}

func kubernetesBatchError(entries []kubernetesConfigEntry, failed int, completed []string, cause error) error {
	pending := []string{}
	for _, entry := range entries[failed+1:] {
		pending = append(pending, entry.stack)
	}
	list := func(names []string) string {
		if len(names) == 0 {
			return "(none)"
		}
		return strings.Join(names, ", ")
	}
	return fmt.Errorf("Kubernetes batch failed at %s %s; completed: %s; not started: %s; failed stack may be partially applied; retain receipts and retry: %w",
		entries[failed].operation, entries[failed].stack, list(completed), list(pending), cause)
}
