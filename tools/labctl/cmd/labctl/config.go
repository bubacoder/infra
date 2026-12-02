package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func runConfig(ctx context.Context, controller *labctl.Controller, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "apply":
			return runConfigApply(ctx, controller, args[1:], stderr)
		case "migrate":
			return runConfigMigrate(controller, args[1:], stderr)
		case "validate":
			return runConfigValidate(controller, args[1:], stderr)
		case "exec":
			return runConfigExec(ctx, controller.Root, args[1:], controller.Out, stderr)
		case "env":
			return runConfigEnv(controller.Root, args[1:], controller.Out, stderr)
		case "compare-secret":
			return runConfigCompareSecret(controller.Root, args[1:], controller.Out, stderr)
		}
	}
	fmt.Fprintln(stderr, "Error: expected config apply, config migrate, config validate, config exec, config env or config compare-secret")
	return 2
}

func runConfigValidate(controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config validate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	filename, err := selector.resolve(controller.Root, "compose")
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	if err := labctl.ValidateDockerConfig(filename); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	fmt.Fprintln(controller.Out, "Docker services configuration is valid; Secret files not read")
	return 0
}

func runConfigMigrate(controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	var backend string
	flags.StringVar(&backend, "backend", "compose", "manifest backend: compose or kubernetes")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	if backend != "compose" && backend != "kubernetes" {
		fmt.Fprintln(stderr, "Error: --backend must be compose or kubernetes")
		return 2
	}
	filename, err := selector.resolve(controller.Root, backend)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	backup, err := labctl.MigrateServicesConfig(filename)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		if backup != "" {
			fmt.Fprintln(stderr, "Original backup retained:", backup)
		}
		return 1
	}
	if backup == "" {
		fmt.Fprintln(controller.Out, "Services file already uses the flat format")
	} else {
		fmt.Fprintln(controller.Out, "Migrated services file; original backup:", backup)
	}
	return 0
}

func runConfigApply(ctx context.Context, controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config apply", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var mode string
	var selector configSelector
	var options labctl.DockerOptions
	var backend string
	var kubernetes labctl.KubernetesOptions
	registerKubernetesFlags(flags, &backend, &kubernetes)
	selector.register(flags, true)
	flags.StringVar(&mode, "mode", "", "override operation for every service")
	flags.StringVar(&mode, "m", "", "alias for --mode")
	flags.BoolVar(&options.PullBeforeStart, "pull-before-start", false,
		"pull images before starting services")
	flags.BoolVar(&options.Quiet, "quiet", false, "use quiet mode for image pulls")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	if err := validateEnvironmentFlags(kubernetes.Environment); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	if backend != "compose" && backend != "kubernetes" {
		fmt.Fprintln(stderr, "Error: --backend must be compose or kubernetes")
		return 2
	}
	invalid := false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "backend", "config", "c", "profile", "mode", "m":
			return
		}
		composeFlag := f.Name == "pull-before-start" || f.Name == "quiet"
		targetFlag := f.Name == "kubeconfig" || f.Name == "context" ||
			f.Name == "state-dir" || f.Name == "konverter"
		if (backend == "compose" && !composeFlag) || (backend == "kubernetes" && !targetFlag) {
			fmt.Fprintf(stderr, "Error: --%s is not supported for %s config apply; Kubernetes conversion settings belong in the services file\n", f.Name, backend)
			invalid = true
		}
	})
	if invalid {
		return 2
	}
	config, err := selector.resolve(controller.Root, backend)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	if backend == "kubernetes" {
		if err := controller.ApplyKubernetesConfig(ctx, commandRunner{}, config, mode, kubernetes); err != nil {
			fmt.Fprintln(stderr, "Error:", err)
			return 1
		}
		return 0
	}
	options.SkipLocalhostLink = selector.profile != ""
	if err := controller.ApplyConfig(ctx, config, mode, options); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
