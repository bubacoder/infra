package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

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
	if err := validateEnvironmentFlags(kubernetes.Environment); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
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
