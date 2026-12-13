package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func runConfig(ctx context.Context, controller *labctl.Controller, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "plan":
			return runConfigPlan(ctx, controller, args[1:], stderr)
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
	fmt.Fprintln(stderr, "Error: expected config apply, config plan, config migrate, config validate, config exec, config env or config compare-secret")
	return 2
}

func runConfigValidate(controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config validate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	var requested string
	flags.StringVar(&requested, "backend", "", "optional manifest backend assertion")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	if _, err := selector.resolve(controller.Root, requested); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	filename, backend, err := selector.resolveBackend(controller.Root, requested)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	validate := labctl.ValidateDockerConfig
	label := "Docker"
	if backend == "kubernetes" {
		validate = labctl.ValidateKubernetesConfig
		label = "Kubernetes"
	}
	if err := validate(filename); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	fmt.Fprintf(controller.Out, "%s services configuration is valid; Secret files not read\n", label)
	return 0
}

func runConfigMigrate(controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config migrate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	var backend string
	flags.StringVar(&backend, "backend", "", "optional manifest backend assertion")
	var embeddedStacks []string
	flags.Func("embedded-logging-stack", "migrate one stack after verifying its embedded logging matches the external policy (repeatable)", func(value string) error {
		if value == "" {
			return fmt.Errorf("stack name is required")
		}
		embeddedStacks = append(embeddedStacks, value)
		return nil
	})
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	filename, selectedBackend, err := selector.resolveBackend(controller.Root, backend)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	var backup string
	if len(embeddedStacks) != 0 {
		if selectedBackend != "kubernetes" {
			fmt.Fprintln(stderr, "Error: embedded logging migration requires a Kubernetes profile")
			return 2
		}
		backup, err = labctl.MigrateEmbeddedLogging(filename, controller.DockerStacks, embeddedStacks)
	} else {
		backup, err = labctl.MigrateServicesConfig(filename)
	}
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
	explicitConfig := false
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
	requested := ""
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "backend" {
			requested = backend
		}
		if f.Name == "config" || f.Name == "c" || f.Name == "profile" {
			explicitConfig = true
		}
	})
	if backend != "compose" && backend != "kubernetes" {
		fmt.Fprintln(stderr, "Error: --backend must be compose or kubernetes")
		return 2
	}
	if requested != "" || (selector.file == "" && selector.profile == "") {
		if !validConfigApplyFlags(flags, backend, stderr) {
			return 2
		}
		if backend == "kubernetes" {
			if selector.file == "" && selector.profile == "" {
				fmt.Fprintln(stderr, "Error: Kubernetes config apply requires explicit --config or --profile")
				return 1
			}
		}
	}
	if _, err := selector.resolve(controller.Root, requested); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	// No selector retains the local Docker-host manifest, but its declared
	// backend is still authoritative. Target settings are never inferred.
	if selector.file == "" && selector.profile == "" {
		selector.file = filepath.Join(controller.ProfilesDir, controller.Hostname, "services.yaml")
	}
	config, selected, err := selector.resolveBackend(controller.Root, requested)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	backend = selected
	if !validConfigApplyFlags(flags, backend, stderr) {
		return 2
	}
	if backend == "kubernetes" {
		if err := controller.ApplyKubernetesConfig(ctx, commandRunner{}, config, mode, kubernetes); err != nil {
			fmt.Fprintln(stderr, "Error:", err)
			return 1
		}
		return 0
	}
	options.SkipLocalhostLink = explicitConfig
	if err := controller.ApplyConfig(ctx, config, mode, options); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}

func validConfigApplyFlags(flags *flag.FlagSet, backend string, stderr io.Writer) bool {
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
	return !invalid
}
