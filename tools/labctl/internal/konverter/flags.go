package konverter

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

type cliOptions struct {
	composeFile      string
	outputFile       string
	configFiles      []string
	clusterEnv       string
	envOverlay       string
	env              environment
	networkPolicy    string
	publishMode      string
	devicePolicy     string
	dependencyPolicy string
	loggingPolicy    string
	traefikNamespace string
	traefikSelector  map[string]string
	initServices     []string
	recreateServices []string
	secretMappings   map[string]projectinput.SecretReference
	verbose          bool
	allowUnsupported bool
	automountToken   bool
}

type environment map[string]string

func (e environment) String() string { return "KEY=VALUE (repeatable)" }
func (e environment) Set(value string) error {
	key, value, ok := strings.Cut(value, "=")
	if !ok || key == "" {
		return fmt.Errorf("expected KEY=VALUE")
	}
	e[key] = value
	return nil
}

func (o *cliOptions) flags(stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet("konverter", flag.ContinueOnError)
	flags.SetOutput(stderr)
	composeSet := false
	flags.Func("config", "explicit versioned converter YAML configuration (repeatable; top-level settings must not overlap); CLI flags override file settings", func(value string) error {
		if value == "" {
			return fmt.Errorf("--config requires a nonempty file path")
		}
		o.configFiles = append(o.configFiles, value)
		return nil
	})
	flags.Func("compose", "Compose file (required; only one file supported)", func(value string) error {
		if composeSet {
			return fmt.Errorf("multiple Compose files/overrides are not supported yet")
		}
		composeSet = true
		o.composeFile = value
		return nil
	})
	flags.StringVar(&o.outputFile, "output", "", "output file (default: <input>-k8s.<ext>)")
	flags.StringVar(&o.outputFile, "o", "", "alias for --output")
	flags.BoolVar(&o.verbose, "verbose", false, "report successful conversion")
	flags.BoolVar(&o.verbose, "v", false, "alias for --verbose")
	flags.BoolVar(&o.allowUnsupported, "allow-unsupported", false, "explicitly omit selected unsupported fields (build, dependencies, env_file, deploy settings, network aliases); device policy is independent; emit warnings for every omission")
	flags.StringVar(&o.devicePolicy, "device-policy", o.devicePolicy, "devices: reject (default, including partial mode), disabled (warn and omit), or enabled (require configured per-service profiles)")
	flags.BoolVar(&o.automountToken, "automount-service-account-token", false, "explicitly mount the namespace default service account API token in all generated Pods and initializers; no RBAC is created")
	flags.StringVar(&o.clusterEnv, "cluster-env-path", "", "directory for parent/cluster generic and service-specific .env files")
	overlaySet := false
	flags.Func("env-overlay-path", "explicit directory for .env and .env.<service-key> overrides after all normal env files; no parent lookup", func(value string) error {
		if overlaySet || value == "" {
			return fmt.Errorf("--env-overlay-path requires one nonempty directory; repeated overlays are unsupported")
		}
		overlaySet = true
		o.envOverlay = value
		return nil
	})
	flags.Var(o.env, "env", "explicit Compose interpolation input KEY=VALUE; no ambient environment or .env discovery")
	flags.StringVar(&o.networkPolicy, "network-policy", o.networkPolicy, "named Compose networks: cilium (default), reject, or none (no generated isolation)")
	flags.StringVar(&o.publishMode, "publish-mode", o.publishMode, "published ports: loadbalancer (default, preserve published TCP/UDP ports alongside Traefik) or nodeport (Traefik takes precedence)")
	flags.StringVar(&o.traefikNamespace, "traefik-namespace", "", "explicit controller namespace for optional narrow Cilium ingress grants; requires --traefik-pod-selector")
	flags.Func("traefik-pod-selector", "controller Pod label KEY=VALUE (repeatable, all must match); requires --traefik-namespace and Cilium", func(value string) error {
		key, label, ok := strings.Cut(value, "=")
		if !ok || key == "" || label == "" {
			return fmt.Errorf("expected nonempty KEY=VALUE controller label")
		}
		if _, exists := o.traefikSelector[key]; exists {
			return fmt.Errorf("duplicate controller Pod label")
		}
		o.traefikSelector[key] = label
		return nil
	})
	flags.StringVar(&o.dependencyPolicy, "dependency-policy", o.dependencyPolicy, "cross-service started/healthy dependencies: reject (default) or app-retry (explicitly no startup ordering)")
	flags.StringVar(&o.loggingPolicy, "logging-policy", o.loggingPolicy, "Docker json-file logging: reject (default) or cluster (explicitly use unchanged node logging)")
	flags.Func("init-service", "explicit one-shot Compose service to embed as its dependent's initContainer (repeatable)", func(value string) error {
		if value == "" {
			return fmt.Errorf("init service name is required")
		}
		o.initServices = append(o.initServices, value)
		return nil
	})
	flags.Func("recreate-service", "explicit single-instance service to roll out with Recreate/downtime (repeatable)", func(value string) error {
		if value == "" {
			return fmt.Errorf("service name is required")
		}
		o.recreateServices = append(o.recreateServices, value)
		return nil
	})
	flags.Func("secret-map", "existing same-namespace Secret reference COMPOSE=SECRET/KEY (repeatable; source files never read)", func(value string) error {
		name, reference, ok := strings.Cut(value, "=")
		secret, key, hasKey := strings.Cut(reference, "/")
		if !ok || !hasKey || name == "" || secret == "" || key == "" || strings.Contains(key, "/") {
			return fmt.Errorf("expected COMPOSE=SECRET/KEY")
		}
		if _, exists := o.secretMappings[name]; exists {
			return fmt.Errorf("duplicate Compose secret mapping")
		}
		o.secretMappings[name] = projectinput.SecretReference{Name: secret, Key: key}
		return nil
	})
	return flags
}
