package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

type commandRunner struct{}

func (commandRunner) Run(ctx context.Context, executable string, invocation labctl.Invocation) error {
	path, err := exec.LookPath(executable)
	if err != nil {
		return fmt.Errorf("executable %q not found", executable)
	}
	command := exec.CommandContext(ctx, path, invocation.Args...)
	command.Stdin, command.Stdout, command.Stderr = invocation.Stdin, invocation.Stdout, invocation.Stderr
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
