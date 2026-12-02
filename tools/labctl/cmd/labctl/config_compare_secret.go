package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func runConfigCompareSecret(root string, args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config compare-secret", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var stack, name, reference string
	var selector configSelector
	selector.register(flags, false)
	flags.StringVar(&stack, "stack", "", "declared stack")
	flags.StringVar(&name, "name", "", "variable to compare")
	flags.StringVar(&reference, "file", "", "private comparison file")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || reference == "" {
		return 2
	}
	filename, err := selector.resolve(root, "compose")
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 2
	}
	matches, err := labctl.CompareDockerVariableFile(filename, stack, name, reference)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	if !matches {
		fmt.Fprintln(out, "Credentials differ.")
		return 3
	}
	fmt.Fprintln(out, "Credentials match.")
	return 0
}
