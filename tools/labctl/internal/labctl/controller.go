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
	if !ValidOperation(operation) {
		return fmt.Errorf("unknown operation %q", operation)
	}
	category, service, err := splitStack(stack)
	if err != nil {
		return err
	}
	dir := c.hostConfigDir()
	config, err := loadServicesConfig(filepath.Join(dir, "services.yaml"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w; create the manifest using config-example/docker/myhost/services.yaml as a template", err)
		}
		return err
	}
	var settings dockerSettings
	for _, entry := range config.Services {
		if selected, ok := entry[stack]; ok {
			settings = selected.Settings
		}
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
	if !options.SkipLocalhostLink {
		c.createLocalhostLink(filepath.Dir(hostConfigDir))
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
