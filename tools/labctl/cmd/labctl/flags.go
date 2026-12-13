package main

import (
	"errors"
	"flag"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func registerKubernetesFlags(flags *flag.FlagSet, backend *string, options *labctl.KubernetesOptions) {
	flags.StringVar(backend, "backend", "compose", "compose or kubernetes")
	flags.StringVar(&options.Kubeconfig, "kubeconfig", "", "explicit Kubernetes client configuration")
	flags.StringVar(&options.Context, "context", "", "explicit Kubernetes context")
	flags.StringVar(&options.StateDir, "state-dir", "", "private directory for stack ownership receipts")
	flags.StringVar(&options.Konverter, "konverter", "", "Konverter executable (required for Kubernetes up)")
	flags.Func("converter-config", "explicit Konverter config (repeatable)", func(value string) error {
		if value == "" {
			return errors.New("--converter-config requires a file")
		}
		options.ConverterConfigs = append(options.ConverterConfigs, value)
		return nil
	})
	flags.StringVar(&options.ClusterEnvPath, "cluster-env-path", "", "explicit Konverter cluster environment directory")
	flags.StringVar(&options.EnvOverlayPath, "env-overlay-path", "", "explicit Konverter environment overlay directory")
	flags.BoolVar(&options.EmbeddedApplicationLogging, "embedded-application-logging", false, "activate service-local x-konverter application logging")
	flags.StringVar(&options.LoggingPolicy, "logging-policy", "", "explicit Konverter Docker logging policy (reject or cluster)")
	flags.StringVar(&options.DependencyPolicy, "dependency-policy", "", "explicit Konverter dependency policy (reject or app-retry)")
	flags.Func("env", "explicit Konverter interpolation KEY=VALUE (repeatable)", func(value string) error {
		options.Environment = append(options.Environment, value)
		return nil
	})
}

func validateEnvironmentFlags(values []string) error {
	for _, value := range values {
		key, _, ok := strings.Cut(value, "=")
		if !ok || key == "" {
			return errors.New("--env requires KEY=VALUE")
		}
	}
	return nil
}
