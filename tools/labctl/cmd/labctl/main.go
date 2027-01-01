// labctl manages Compose stacks and explicitly selected Kubernetes stacks.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
	"github.com/sirupsen/logrus"
)

func main() {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "config" && args[1] == "plan" {
		// Dependency logs bypass labctl's preview diagnostics and can include
		// private input paths or interpolated values.
		logrus.SetOutput(io.Discard)
	}
	os.Exit(run(context.Background(), args, os.Stdout, os.Stderr))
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
	case "secret":
		return runSecret(controller, args[1:], stderr)
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "Error: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(writer io.Writer) {
	fmt.Fprintln(writer, `Usage:
  labctl secret list (--config FILE|--profile NAME) [--stack CATEGORY/NAME|--defaults]
  labctl secret set (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) [--stdin] [--replace] NAME
  labctl secret edit (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) NAME
  labctl secret show (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) [--yes] NAME
  labctl secret delete (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) [--yes] NAME
  labctl config apply [--config FILE|--profile NAME] [--mode OPERATION] [--pull-before-start]
  labctl config plan (--config FILE|--profile NAME) [--stack CATEGORY/NAME] [--mode OPERATION] [--convert] [target options]
  labctl config migrate (--config FILE|--profile NAME) [--backend compose|kubernetes]
  labctl config validate (--config FILE|--profile NAME) [--backend compose|kubernetes]
  labctl config exec (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) --name VAR [--name VAR ...] -- COMMAND [ARG ...]
  labctl config env (--config FILE|--profile NAME) (--stack CATEGORY/NAME|--defaults) [--name VAR ...]
  labctl config compare-secret (--config FILE|--profile NAME) --stack CATEGORY/NAME --name VAR --file FILE
  labctl config apply (--config FILE|--profile NAME) [target options] [--mode up|down]
  labctl service OPERATION CATEGORY/NAME [options]
  labctl service OPERATION CATEGORY/NAME (--config FILE|--profile NAME) [target options]
  labctl service status CATEGORY/NAME [--config FILE|--profile NAME] [target options]
  labctl service up CATEGORY/NAME --backend kubernetes --kubeconfig FILE --context NAME --state-dir DIR [--converter-config FILE ...] [--release-claim NAMESPACE/NAME ...] [--timeout DURATION]
  labctl service down CATEGORY/NAME --backend kubernetes --kubeconfig FILE --context NAME --state-dir DIR [--timeout DURATION]
  labctl service uninstall CATEGORY/NAME --backend kubernetes --kubeconfig FILE --context NAME --state-dir DIR [--delete-data] [--confirm-uninstall]
  labctl service redeploy CATEGORY/NAME --profile NAME [--confirm-data-loss]

Config commands read backend: compose|kubernetes from the services file.
Legacy files default to Compose unless --backend is explicitly selected.
Kubernetes targets come from the selected services file or explicit flags.
Compose operations: pull, up, down, restart, recreate, config, logs
Kubernetes operations: up, down (scale to zero), uninstall and redeploy (preview by default)
Status is read-only and reports observations, not application acceptance.
Config plan is offline; --convert runs the bundled converter but never kubectl.`)
}
