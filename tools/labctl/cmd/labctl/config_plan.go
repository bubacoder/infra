package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func runConfigPlan(ctx context.Context, controller *labctl.Controller, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config plan", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	var requested string
	var options labctl.PlanOptions
	flags.StringVar(&requested, "backend", "", "optional manifest backend assertion")
	flags.StringVar(&options.Stack, "stack", "", "select one registered stack")
	flags.StringVar(&options.Mode, "mode", "", "override the planned operation")
	flags.BoolVar(&options.Convert, "convert", false, "run offline Kubernetes conversion to list resource identities")
	flags.StringVar(&options.Kubernetes.Kubeconfig, "kubeconfig", "", "explicit Kubernetes configuration path (not read)")
	flags.StringVar(&options.Kubernetes.Context, "context", "", "explicit Kubernetes context (not contacted)")
	flags.StringVar(&options.Kubernetes.StateDir, "state-dir", "", "durable ownership state directory (not read)")
	flags.StringVar(&options.Kubernetes.Konverter, "konverter", "", "trusted converter executable for --convert")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	filename, backend, err := selector.resolveBackend(controller.Root, requested)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	if backend == "compose" && (options.Kubernetes.Kubeconfig != "" || options.Kubernetes.Context != "" || options.Kubernetes.StateDir != "" || options.Kubernetes.Konverter != "") {
		fmt.Fprintln(stderr, "Error: Kubernetes target/converter flags are not supported for Compose plans")
		return 2
	}
	if options.Kubernetes.Konverter != "" && !options.Convert {
		fmt.Fprintln(stderr, "Error: --konverter requires --convert")
		return 2
	}
	if err := controller.PlanConfig(ctx, commandRunner{}, filename, backend, options); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
