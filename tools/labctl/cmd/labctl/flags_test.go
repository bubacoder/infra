package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

func TestKubernetesRepeatableFlagsPreserveOrderAndValues(t *testing.T) {
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var backend string
	var options labctl.KubernetesOptions
	registerKubernetesFlags(flags, &backend, &options)
	err := flags.Parse([]string{
		"--converter-config", "first.yaml", "--converter-config", "second.yaml",
		"--env", "EMPTY=", "--env", "VALUE=contains=equals", "--env", "VALUE=last",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateEnvironmentFlags(options.Environment); err != nil {
		t.Fatal(err)
	}
	if backend != "compose" {
		t.Fatalf("default backend = %q", backend)
	}
	if !reflect.DeepEqual(options.ConverterConfigs, []string{"first.yaml", "second.yaml"}) {
		t.Fatalf("converter configs = %q", options.ConverterConfigs)
	}
	if !reflect.DeepEqual(options.Environment, []string{"EMPTY=", "VALUE=contains=equals", "VALUE=last"}) {
		t.Fatalf("environment = %q", options.Environment)
	}
}

func TestInvalidEnvironmentFlagsDoNotLeakValues(t *testing.T) {
	t.Setenv("LABCTL_ROOT", t.TempDir())
	for _, command := range [][]string{
		{"service", "up", "tools/demo", "--backend", "kubernetes"},
		{"config", "apply", "--backend", "kubernetes"},
	} {
		for _, value := range []string{"sensitive-value", "=sensitive-value", ""} {
			for _, joined := range []bool{false, true} {
				args := append([]string(nil), command...)
				if joined {
					args = append(args, "--env="+value)
				} else {
					args = append(args, "--env", value)
				}
				var stdout, stderr bytes.Buffer
				code := run(context.Background(), args, &stdout, &stderr)
				if code != 2 || stdout.Len() != 0 || stderr.String() != "Error: --env requires KEY=VALUE\n" {
					t.Fatalf("command %q joined %t: code = %d, stdout = %q, stderr = %q", strings.Join(command, " "), joined, code, stdout.String(), stderr.String())
				}
			}
		}
	}
}
