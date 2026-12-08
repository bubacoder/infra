package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
	"golang.org/x/term"
)

func runSecret(controller *labctl.Controller, args []string, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Error: expected secret list, set, edit, show or delete")
		return 2
	}
	operation := args[0]
	if operation != "list" && operation != "set" && operation != "edit" && operation != "show" && operation != "delete" {
		fmt.Fprintln(stderr, "Error: unknown secret operation")
		return 2
	}
	flags := flag.NewFlagSet("labctl secret "+operation, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var selector configSelector
	selector.register(flags, true)
	var stack string
	var defaults bool
	var stdin, replace, yes bool
	flags.StringVar(&stack, "stack", "", "limit to one stack")
	flags.BoolVar(&defaults, "defaults", false, "limit to defaults")
	flags.BoolVar(&stdin, "stdin", false, "read secret from standard input")
	flags.BoolVar(&replace, "replace", false, "allow replacement of an existing secret")
	flags.BoolVar(&yes, "yes", false, "confirm deletion or terminal display")
	if err := flags.Parse(args[1:]); err != nil || (defaults && stack != "") ||
		(operation == "list" && flags.NArg() != 0) || (operation != "list" && (flags.NArg() != 1 || (!defaults && stack == ""))) ||
		(stdin && operation != "set") || (replace && operation != "set") || (yes && operation != "show" && operation != "delete") {
		return 2
	}
	filename, backend, err := selector.resolveBackend(controller.Root, "")
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	entries, err := labctl.SecretDeclarations(filename, backend)
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	if operation == "list" {
		for _, entry := range entries {
			if defaults && entry.Scope != "defaults" || stack != "" && entry.Scope != stack {
				continue
			}
			fmt.Fprintf(controller.Out, "%s\t%s\t%s\n", entry.Scope, entry.Name, entry.Kind)
		}
		return 0
	}
	scope := stack
	if defaults {
		scope = "defaults"
	}
	store, err := labctl.OpenSecretStore(filename, backend)
	if err == nil {
		switch operation {
		case "show":
			if output, ok := controller.Out.(*os.File); ok && term.IsTerminal(int(output.Fd())) && !yes {
				err = fmt.Errorf("showing a secret on a terminal requires --yes")
				break
			}
			var value []byte
			value, err = store.Read(scope, flags.Arg(0))
			if err == nil {
				_, err = controller.Out.Write(value)
			}
		case "set", "edit":
			var value []byte
			if stdin {
				value, err = labctl.ReadSecretInput(os.Stdin)
			} else if !term.IsTerminal(int(os.Stdin.Fd())) {
				err = fmt.Errorf("interactive input requires a terminal; use --stdin for piped input")
			} else {
				fmt.Fprint(stderr, "Enter secret (input hidden): ")
				value, err = term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(stderr)
			}
			if err == nil && operation == "edit" {
				_, err = store.Read(scope, flags.Arg(0))
			}
			if err == nil {
				err = store.Put(scope, flags.Arg(0), value, replace || operation == "edit")
			}
		case "delete":
			if !yes {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					err = fmt.Errorf("non-interactive deletion requires --yes")
					break
				}
				fmt.Fprintf(stderr, "Delete %s from %s? Type yes: ", flags.Arg(0), scope)
				answer, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
				if readErr != nil || strings.TrimSpace(answer) != "yes" {
					err = fmt.Errorf("deletion not confirmed")
					break
				}
			}
			err = store.Delete(scope, flags.Arg(0))
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
