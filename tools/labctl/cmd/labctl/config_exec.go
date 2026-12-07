package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

// The child receives only explicitly requested values; labctl never prints
// them. The caller must trust the executable and its output.
func runConfigExec(ctx context.Context, root string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config exec", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var stack string
	var selector configSelector
	var defaults bool
	var names []string
	selector.register(flags, false)
	flags.StringVar(&stack, "stack", "", "declared stack")
	flags.BoolVar(&defaults, "defaults", false, "use shared defaults without stack overrides")
	flags.Func("name", "variable to pass to the child (repeatable)", func(value string) error {
		if value == "" {
			return errors.New("variable name is required")
		}
		names = append(names, value)
		return nil
	})
	if err := flags.Parse(args); err != nil || flags.NArg() == 0 {
		return 2
	}
	if defaults == (stack != "") {
		fmt.Fprintln(stderr, "Error: select exactly one of --stack or --defaults")
		return 2
	}
	filename, err := selector.resolve(root, "compose")
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	var values map[string]string
	backend, err := labctl.ConfigBackend(filename, "")
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	if backend == "kubernetes" && defaults {
		fmt.Fprintln(stderr, "Error: Kubernetes config exec requires a selected stack")
		return 2
	}
	if backend == "kubernetes" {
		values, err = labctl.ResolveKubernetesVariables(filename, stack, names)
	} else if defaults {
		values, err = labctl.ResolveDockerDefaults(filename, names)
	} else {
		values, err = labctl.ResolveDockerVariables(filename, stack, names)
	}
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	cmd := exec.CommandContext(ctx, flags.Arg(0), flags.Args()[1:]...)
	cmd.Env = os.Environ()
	for name, value := range values {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		// The child may include private values in its error; don't relay it.
		fmt.Fprintln(stderr, "Error: configuration child failed")
		return 1
	}
	return 0
}
