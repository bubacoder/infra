package labctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Controller) Service(
	ctx context.Context,
	operation, stack string,
	options DockerOptions,
) error {
	return c.dockerServiceConfig(ctx, operation, stack, "", false, options)
}

// ServiceConfig requires a registered stack and resolves only its private inputs.
// It never applies other entries or changes the localhost link.
func (c *Controller) ServiceConfig(ctx context.Context, commands Commands, backend, filename, operation, stack string, docker DockerOptions, kubernetes KubernetesOptions) error {
	if _, _, err := splitStack(stack); err != nil {
		return err
	}
	if backend == "kubernetes" {
		entries, err := c.loadKubernetesConfigSelection(filename, operation, kubernetes, stack)
		if err != nil {
			return err
		}
		entry := entries[0]
		return c.KubernetesService(ctx, commands, operation, stack, entry.options)
	}
	if backend != "compose" {
		return errors.New("unknown services backend")
	}
	return c.dockerServiceConfig(ctx, operation, stack, filename, true, docker)
}

func (c *Controller) dockerServiceConfig(ctx context.Context, operation, stack, filename string, registered bool, options DockerOptions) error {
	if !ValidOperation(operation) {
		return fmt.Errorf("unknown operation %q", operation)
	}
	category, service, err := splitStack(stack)
	if err != nil {
		return err
	}
	if filename == "" {
		filename = filepath.Join(c.hostConfigDir(), "services.yaml")
	}
	dir := filepath.Dir(filename)
	config, err := loadServicesConfig(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w; create the manifest using config-example/profiles/docker-host/services.yaml as a template", err)
		}
		return err
	}
	if registered {
		if err := validateDockerStates(config); err != nil {
			return err
		}
	}
	var settings dockerSettings
	found := false
	for _, entry := range config.Services {
		if selected, ok := entry[stack]; ok {
			settings = selected.Settings
			found = true
		}
	}
	if registered && !found {
		return errors.New("stack is not registered in selected services configuration")
	}
	env, err := resolveDockerSettings(dir, config.Defaults, settings)
	if err != nil {
		return err
	}
	options.secretValues = dockerSecretValues(env, config.Defaults, settings)
	return c.service(ctx, category, service, operation, options, env)
}

func (c *Controller) ApplyConfig(
	ctx context.Context,
	configFile, stateOverride string,
	options DockerOptions,
) error {
	hostConfigDir := c.hostConfigDir()
	if configFile == "" {
		configFile = filepath.Join(hostConfigDir, "services.yaml")
	} else {
		hostConfigDir = filepath.Dir(configFile)
	}
	config, err := loadServicesConfig(configFile)
	if err != nil {
		return err
	}
	if stateOverride != "" && !ValidOperation(stateOverride) {
		return fmt.Errorf("unknown operation %q", stateOverride)
	}
	// Prepare every stack before changing the localhost link or invoking Docker.
	// Keep the effective operation and private inputs together in manifest order.
	type servicePlan struct {
		stack, operation string
		env              map[string]string
		secretValues     []string
	}
	var plans []servicePlan
	for _, entry := range config.Services {
		for stack, service := range entry {
			operation := service.State
			if stateOverride != "" {
				operation = stateOverride
			}
			if operation != "" && !ValidOperation(strings.ToLower(operation)) {
				return fmt.Errorf("unknown operation for stack %s", stack)
			}
			env, err := resolveDockerSettings(hostConfigDir, config.Defaults, service.Settings)
			if err != nil {
				return fmt.Errorf("%s: %w", stack, err)
			}
			if operation == "" {
				operation = "up"
			}
			plans = append(plans, servicePlan{
				stack:        stack,
				operation:    strings.ToLower(operation),
				env:          env,
				secretValues: dockerSecretValues(env, config.Defaults, service.Settings),
			})
		}
	}
	fmt.Fprintln(c.Out, "Init...")
	if !options.SkipLocalhostLink && configFile == filepath.Join(c.hostConfigDir(), "services.yaml") {
		if err := c.createLocalhostLink(c.ProfilesDir); err != nil {
			return err
		}
	}
	for _, plan := range plans {
		categoryPath, serviceName, _ := splitStack(plan.stack)
		stackOptions := options
		stackOptions.secretValues = plan.secretValues
		if err := c.service(ctx, categoryPath, serviceName,
			plan.operation, stackOptions, plan.env); err != nil {
			return err
		}
	}
	return nil
}
