// labctl manages Compose stacks and explicitly selected Kubernetes stacks.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := os.Getenv("LABCTL_ROOT")
	if root == "" {
		var err error
		root, err = os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, "Error:", err)
			return 1
		}
	}
	hostname, err := os.Hostname()
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	controller := labctl.New(root, hostname, dockerRunner{}, stdout, stderr)
	if len(args) == 0 {
		usage(stderr)
		return 2
	}

	switch args[0] {
	case "config":
		return runConfig(ctx, controller, args[1:], stderr)
	case "service":
		return runService(ctx, controller, args[1:], stderr)
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "Error: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func runConfig(
	ctx context.Context,
	controller *labctl.Controller,
	args []string,
	stderr io.Writer,
) int {
	if len(args) == 0 || args[0] != "apply" {
		fmt.Fprintln(stderr, "Error: expected config apply")
		return 2
	}
	flags := flag.NewFlagSet("labctl config apply", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var config, mode string
	var options labctl.DockerOptions
	flags.StringVar(&config, "config", "", "path to services configuration")
	flags.StringVar(&config, "c", "", "alias for --config")
	flags.StringVar(&mode, "mode", "", "override operation for every service")
	flags.StringVar(&mode, "m", "", "alias for --mode")
	flags.BoolVar(&options.PullBeforeStart, "pull-before-start", false,
		"pull images before starting services")
	flags.BoolVar(&options.Quiet, "quiet", false, "use quiet mode for image pulls")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return 2
	}
	if err := controller.ApplyConfig(ctx, config, mode, options); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}

func runService(
	ctx context.Context,
	controller *labctl.Controller,
	args []string,
	stderr io.Writer,
) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "Error: service requires an operation and category/name")
		return 2
	}
	operation, name := args[0], args[1]
	if !labctl.ValidOperation(operation) {
		fmt.Fprintf(stderr, "Error: unknown operation %q\n", operation)
		return 2
	}
	flags := flag.NewFlagSet("labctl service", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var options labctl.DockerOptions
	var backend string
	var timeout time.Duration
	var kubernetes labctl.KubernetesOptions
	registerKubernetesFlags(flags, &backend, &kubernetes)
	flags.DurationVar(&timeout, "timeout", 0, "Kubernetes operation timeout (for example 5m)")
	flags.BoolVar(&options.PullBeforeStart, "pull-before-start", false,
		"pull images before starting the service")
	flags.BoolVar(&options.Quiet, "quiet", false, "use quiet mode for image pulls")
	flags.BoolVar(&options.Follow, "follow", false, "follow logs")
	flags.BoolVar(&options.Follow, "f", false, "alias for --follow")
	flags.StringVar(&options.Tail, "tail", "all", "number of log lines from the end")
	flags.StringVar(&options.Tail, "n", "all", "alias for --tail")
	flags.StringVar(&options.Since, "since", "", "show logs since a timestamp")
	flags.StringVar(&options.Since, "s", "", "alias for --since")
	flags.BoolVar(&options.Timestamps, "timestamps", false, "show log timestamps")
	flags.BoolVar(&options.Timestamps, "t", false, "alias for --timestamps")
	if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
		return 2
	}
	kubeFlags := map[string]bool{
		"kubeconfig": true, "context": true, "state-dir": true, "konverter": true,
		"converter-config": true, "cluster-env-path": true, "env-overlay-path": true,
		"application-logging": true, "env": true,
		"logging-policy": true, "dependency-policy": true, "timeout": true,
	}
	invalid, timeoutProvided := false, false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutProvided = true
		}
		if f.Name == "backend" {
			return
		}
		if (backend == "compose" && kubeFlags[f.Name]) ||
			(backend == "kubernetes" && !kubeFlags[f.Name]) ||
			(backend == "kubernetes" && operation == "down" &&
				f.Name != "kubeconfig" && f.Name != "context" && f.Name != "state-dir" && f.Name != "timeout") {
			fmt.Fprintf(stderr, "Error: --%s is not supported for this backend/operation\n", f.Name)
			invalid = true
		}
	})
	if invalid {
		return 2
	}
	if timeoutProvided && timeout <= 0 {
		fmt.Fprintln(stderr, "Error: --timeout must be positive")
		return 2
	}
	if backend == "kubernetes" {
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		if err := controller.KubernetesService(ctx, commandRunner{}, operation, name, kubernetes); err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				fmt.Fprintf(stderr, "Error: Kubernetes operation deadline exceeded: %v\n", err)
				return 1
			}
			fmt.Fprintln(stderr, "Error:", err)
			return 1
		}
		return 0
	}
	if backend != "compose" {
		fmt.Fprintln(stderr, "Error: --backend must be compose or kubernetes")
		return 2
	}
	if err := controller.Service(ctx, operation, name, options); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}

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
	flags.StringVar(&options.ApplicationLogging, "application-logging", "", "explicit stack logging policy")
	flags.StringVar(&options.LoggingPolicy, "logging-policy", "", "explicit Konverter Docker logging policy (reject or cluster)")
	flags.StringVar(&options.DependencyPolicy, "dependency-policy", "", "explicit Konverter dependency policy (reject or app-retry)")
	flags.Func("env", "explicit Konverter interpolation KEY=VALUE (repeatable)", func(value string) error {
		key, _, ok := strings.Cut(value, "=")
		if !ok || key == "" {
			return errors.New("--env requires KEY=VALUE")
		}
		options.Environment = append(options.Environment, value)
		return nil
	})
}

func usage(writer io.Writer) {
	fmt.Fprintln(writer, `Usage:
  labctl config apply [--config FILE] [--mode OPERATION] [--pull-before-start]
  labctl service OPERATION CATEGORY/NAME [options]
  labctl service up CATEGORY/NAME --backend kubernetes --kubeconfig FILE --context NAME --state-dir DIR --konverter BIN [--converter-config FILE ...] [--timeout DURATION]
  labctl service down CATEGORY/NAME --backend kubernetes --kubeconfig FILE --context NAME --state-dir DIR [--timeout DURATION]

Compose operations: pull, up, down, restart, recreate, config, logs
Kubernetes operations: up, down (scale to zero; retain resources and data)`)
}

type commandRunner struct{}

func (commandRunner) Run(ctx context.Context, executable string, invocation labctl.Invocation) error {
	path, err := exec.LookPath(executable)
	if err != nil {
		return fmt.Errorf("executable %q not found", executable)
	}
	command := exec.CommandContext(ctx, path, invocation.Args...)
	command.Stdout, command.Stderr = invocation.Stdout, invocation.Stderr
	if err := command.Run(); err != nil {
		// Arguments and generated manifests may contain private configuration.
		return fmt.Errorf("%s failed: %w", executable, err)
	}
	return nil
}

type dockerRunner struct{}

func (dockerRunner) Run(ctx context.Context, invocation labctl.Invocation) error {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return errors.New("Docker executable not found on PATH")
	}
	command := exec.CommandContext(ctx, docker, invocation.Args...)
	command.Stdout = invocation.Stdout
	command.Stderr = invocation.Stderr
	if len(invocation.Env) != 0 {
		command.Env = os.Environ()
		for key, value := range invocation.Env {
			command.Env = append(command.Env, key+"="+value)
		}
	}
	if err := command.Run(); err != nil {
		return fmt.Errorf("docker %s: %w", strings.Join(invocation.Args, " "), err)
	}
	return nil
}
