package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func runConfigEnv(root string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("labctl config env", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var stack string
	var selector configSelector
	var defaults bool
	var names []string
	selector.register(flags, false)
	flags.StringVar(&stack, "stack", "", "declared stack")
	flags.BoolVar(&defaults, "defaults", false, "use shared defaults without stack overrides")
	flags.Func("name", "environment variable to print (repeatable; default: all)", func(value string) error {
		if value == "" {
			return errors.New("variable name is required")
		}
		names = append(names, value)
		return nil
	})
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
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
	values, err := labctl.DockerEnvironment(filename, stack, names)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(values); err != nil {
		fmt.Fprintln(stderr, "Error: cannot write Docker environment")
		return 1
	}
	return 0
}
