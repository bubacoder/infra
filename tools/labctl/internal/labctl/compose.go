package labctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

func (c *Controller) service(
	ctx context.Context,
	category, service, operation string,
	options DockerOptions,
	env map[string]string,
) error {
	composeFiles, err := c.composeInputs(category, service, env, options.secretValues)
	if err != nil {
		return err
	}
	if len(composeFiles) > 1 {
		fmt.Fprintf(c.Out, "  GPU override: %s\n", filepath.Base(composeFiles[1]))
	}

	// Explicitly disable Compose's implicit project .env; application env_file
	// directives remain part of the Compose model.
	envArgs := []string{"--env-file", os.DevNull}
	fileArgs := composeFileArgs(composeFiles)
	baseArgs := append([]string{"compose"}, fileArgs...)
	baseArgs = append(baseArgs, envArgs...)
	if operation == "up" || operation == "recreate" {
		if err := c.createServiceNetworks(ctx, composeFiles, baseArgs, env, options.secretValues); err != nil {
			return err
		}
	}

	switch operation {
	case "pull":
		return c.pull(ctx, composeFiles, envArgs, options.Quiet, env, options.secretValues)
	case "up", "recreate":
		if options.PullBeforeStart {
			if err := c.pull(ctx, composeFiles, envArgs, options.Quiet, env, options.secretValues); err != nil {
				return err
			}
		}
		args := append(baseArgs, "up", "--detach")
		if operation == "recreate" {
			fmt.Fprintf(c.Out, ">>> Recreating %s/%s\n", category, service)
			args = append(args, "--force-recreate")
		} else {
			fmt.Fprintf(c.Out, ">>> Starting %s/%s\n", category, service)
		}
		return c.docker(ctx, args, env, false, options.secretValues)
	case "down":
		fmt.Fprintf(c.Out, ">>> Stopping %s/%s\n", category, service)
		return c.docker(ctx, append(baseArgs, "down"), env, false, options.secretValues)
	case "restart":
		fmt.Fprintf(c.Out, ">>> Restarting %s/%s\n", category, service)
		return c.docker(ctx, append(baseArgs, "restart"), env, false, options.secretValues)
	case "config":
		fmt.Fprintf(c.Out, ">>> Checking %s/%s\n", category, service)
		return c.docker(ctx, append(baseArgs, "config", "--no-interpolate", "--no-env-resolution"), env, false, options.secretValues)
	case "logs":
		fmt.Fprintf(c.Out, ">>> Showing logs for %s/%s\n", category, service)
		logArgs := append([]string{"logs"}, logFlags(options)...)
		return c.docker(ctx, append(baseArgs, logArgs...), env, false, options.secretValues)
	default:
		return fmt.Errorf("unknown operation %q", operation)
	}
}

func (c *Controller) composeInputs(category, service string, env map[string]string, secrets []string) ([]string, error) {
	composeFile := filepath.Join(c.DockerStacks, category, service, service+".yaml")
	if _, err := os.Stat(composeFile); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("Compose file not found: %s", composeFile)
	} else if err != nil {
		return nil, err
	}

	composeFiles := []string{composeFile}
	suffix := env["GPU_COMPOSE_SUFFIX"]
	if suffix != "" {
		if containsDockerSecret(suffix, secrets) {
			return nil, errors.New("GPU compose suffix must not contain a declared secret")
		}
		if filepath.Base(suffix) != suffix || suffix == "." || suffix == ".." {
			return nil, errors.New("invalid GPU compose suffix")
		}
		override := filepath.Join(filepath.Dir(composeFile), service+"-"+suffix+".yaml")
		if _, err := os.Stat(override); err == nil {
			composeFiles = append(composeFiles, override)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return composeFiles, nil
}

func (c *Controller) pull(
	ctx context.Context,
	composeFiles, envArgs []string,
	quiet bool,
	env map[string]string,
	secrets []string,
) error {
	baseArgs := append([]string{"compose"}, composeFileArgs(composeFiles)...)
	baseArgs = append(baseArgs, envArgs...)
	hasBuild := hasBuildDirective(composeFiles[0])
	if len(composeFiles) > 1 {
		document, err := c.resolvedCompose(ctx, baseArgs, env, secrets)
		if err != nil {
			return err
		}
		hasBuild = documentHasBuild(document)
	}
	if hasBuild {
		fmt.Fprintf(c.Out, ">>> Pulling %s\n", composeFiles[0])
		args := slices.Concat(baseArgs, []string{"build", "--pull"})
		if quiet {
			args = append(args, "--quiet")
		}
		buildEnv := make(map[string]string, len(env)+1)
		for key, value := range env {
			buildEnv[key] = value
		}
		buildEnv["COMPOSE_BAKE"] = "true"
		if err := c.docker(ctx, args, buildEnv, false, secrets); err != nil {
			return err
		}
	}
	fmt.Fprintf(c.Out, ">>> Pulling %s\n", composeFiles[0])
	args := slices.Concat(baseArgs, []string{"pull"})
	if hasBuild {
		args = append(args, "--ignore-buildable")
	}
	if quiet {
		args = append(args, "--quiet")
	}
	return c.docker(ctx, args, env, false, secrets)
}

func (c *Controller) docker(
	ctx context.Context,
	args []string,
	env map[string]string,
	quiet bool,
	secrets []string,
) error {
	stdout, stderr := c.Out, c.Err
	if quiet {
		stdout, stderr = io.Discard, io.Discard
	}
	if len(secrets) == 0 {
		return c.Docker.Run(ctx, Invocation{Args: args, Env: env, Stdout: stdout, Stderr: stderr})
	}
	outFilter, errFilter := newDockerRedactor(stdout, secrets), newDockerRedactor(stderr, secrets)
	err := c.Docker.Run(ctx, Invocation{Args: args, Env: env, Stdout: outFilter, Stderr: errFilter})
	if flushErr := outFilter.drain(true); flushErr != nil {
		return errors.New("could not write filtered Docker output")
	}
	if flushErr := errFilter.drain(true); flushErr != nil {
		return errors.New("could not write filtered Docker output")
	}
	return redactDockerError(err, secrets)
}

func composeFileArgs(files []string) []string {
	args := make([]string, 0, len(files)*2)
	for _, file := range files {
		args = append(args, "-f", file)
	}
	return args
}

func logFlags(options DockerOptions) []string {
	var flags []string
	if options.Follow {
		flags = append(flags, "--follow")
	}
	if options.Tail != "" && options.Tail != "all" {
		flags = append(flags, "--tail", options.Tail)
	}
	if options.Since != "" {
		flags = append(flags, "--since", options.Since)
	}
	if options.Timestamps {
		flags = append(flags, "--timestamps")
	}
	return flags
}
