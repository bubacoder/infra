package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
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
	if !labctl.ValidOperation(operation) && operation != "status" && operation != "uninstall" && operation != "redeploy" {
		fmt.Fprintf(stderr, "Error: unknown operation %q\n", operation)
		return 2
	}
	flags := flag.NewFlagSet("labctl service", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var options labctl.DockerOptions
	var backend string
	var timeout time.Duration
	var kubernetes labctl.KubernetesOptions
	var confirmUninstall, deleteData, confirmDataLoss bool
	var selector configSelector
	registerKubernetesFlags(flags, &backend, &kubernetes)
	flags.BoolVar(&confirmUninstall, "confirm-uninstall", false, "confirm deletion of verified Kubernetes resources")
	flags.BoolVar(&deleteData, "delete-data", false, "include owned persistent volume claims")
	flags.BoolVar(&confirmDataLoss, "confirm-data-loss", false, "execute redeploy and delete selected obsolete claims")
	selector.register(flags, true)
	flags.DurationVar(&timeout, "timeout", 0, "Kubernetes operation or Compose status timeout (for example 5m)")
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
	configured := selector.file != "" || selector.profile != ""
	filename := ""
	if configured {
		requested := ""
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "backend" {
				requested = backend
			}
		})
		var err error
		filename, backend, err = selector.resolveBackend(controller.Root, requested)
		if err != nil {
			fmt.Fprintln(stderr, "Error:", err)
			return 2
		}
	}
	kubeFlags := map[string]bool{
		"kubeconfig": true, "context": true, "state-dir": true,
		"converter-config": true, "cluster-env-path": true, "env-overlay-path": true,
		"env":            true,
		"logging-policy": true, "dependency-policy": true, "timeout": true,
		"release-claim": true,
	}
	invalid, timeoutProvided := false, false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "release-claim" {
			if operation != "up" || backend != "kubernetes" {
				fmt.Fprintln(stderr, "Error: --release-claim is supported only for Kubernetes up/reinstall")
				invalid = true
			}
			return
		}
		if f.Name == "timeout" {
			timeoutProvided = true
		}
		if (f.Name == "confirm-uninstall" || f.Name == "delete-data") && operation != "uninstall" {
			fmt.Fprintf(stderr, "Error: --%s is not supported for this operation\n", f.Name)
			invalid = true
			return
		}
		if f.Name == "confirm-data-loss" {
			if operation != "redeploy" || backend != "kubernetes" {
				fmt.Fprintln(stderr, "Error: --confirm-data-loss is supported only for Kubernetes redeploy")
				invalid = true
			}
			return
		}
		if f.Name == "backend" || f.Name == "config" || f.Name == "c" || f.Name == "profile" {
			return
		}
		targetFlag := f.Name == "kubeconfig" || f.Name == "context" || f.Name == "state-dir" || f.Name == "timeout"
		if operation == "uninstall" && backend == "kubernetes" && (f.Name == "confirm-uninstall" || f.Name == "delete-data") {
			return
		}
		if ((operation == "status" || operation == "uninstall") && !targetFlag) ||
			(configured && backend == "kubernetes" && !targetFlag) {
			fmt.Fprintf(stderr, "Error: --%s is not supported; configured conversion settings belong in the services file\n", f.Name)
			invalid = true
			return
		}
		if (backend == "compose" && kubeFlags[f.Name] && !(operation == "status" && f.Name == "timeout")) ||
			(backend == "kubernetes" && !kubeFlags[f.Name]) ||
			(backend == "kubernetes" && (operation == "down" || operation == "status") &&
				f.Name != "kubeconfig" && f.Name != "context" && f.Name != "state-dir" && f.Name != "timeout") {
			fmt.Fprintf(stderr, "Error: --%s is not supported for this backend/operation\n", f.Name)
			invalid = true
		}
	})
	if invalid {
		return 2
	}
	if operation == "uninstall" && backend != "kubernetes" {
		fmt.Fprintln(stderr, "Error: uninstall is supported only for Kubernetes")
		return 2
	}
	if operation == "redeploy" && (backend != "kubernetes" || !configured) {
		fmt.Fprintln(stderr, "Error: redeploy requires a configured Kubernetes profile")
		return 2
	}
	if timeoutProvided && timeout <= 0 {
		fmt.Fprintln(stderr, "Error: --timeout must be positive")
		return 2
	}
	if backend == "compose" && operation == "status" {
		if !timeoutProvided {
			timeout = 30 * time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if backend == "kubernetes" {
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		var err error
		switch {
		case operation == "redeploy":
			err = controller.RedeployConfig(ctx, commandRunner{}, filename, name, kubernetes, confirmDataLoss)
		case operation == "uninstall" && configured:
			err = controller.UninstallConfig(ctx, commandRunner{}, filename, name, kubernetes, confirmUninstall, deleteData)
		case operation == "uninstall":
			err = controller.KubernetesUninstall(ctx, commandRunner{}, name, kubernetes, confirmUninstall, deleteData)
		case operation == "status" && configured:
			err = controller.StatusConfig(ctx, commandRunner{}, filename, backend, name, kubernetes)
		case operation == "status":
			err = controller.KubernetesStatus(ctx, commandRunner{}, name, kubernetes)
		case configured:
			err = controller.ServiceConfig(ctx, commandRunner{}, backend, filename, operation, name, options, kubernetes)
		default:
			err = controller.KubernetesService(ctx, commandRunner{}, operation, name, kubernetes)
		}
		if err != nil {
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
	var err error
	switch {
	case operation == "status":
		if filename == "" {
			filename = filepath.Join(controller.ProfilesDir, controller.Hostname, "services.yaml")
		}
		err = controller.StatusConfig(ctx, commandRunner{}, filename, backend, name, kubernetes)
	case configured:
		err = controller.ServiceConfig(ctx, commandRunner{}, backend, filename, operation, name, options, kubernetes)
	default:
		err = controller.Service(ctx, operation, name, options)
	}
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
