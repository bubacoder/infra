package labctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

func (c *Controller) createServiceNetworks(ctx context.Context, composeFiles, baseArgs []string, env map[string]string, secrets []string) error {
	networks, err := externalNetworks(composeFiles[0])
	if err != nil {
		fmt.Fprintf(c.Err, "Warning: extract networks from %s: %v\n", composeFiles[0], err)
		return nil
	}
	resolve := len(composeFiles) > 1
	for _, network := range networks {
		if strings.Contains(network, "$") {
			resolve = true
			break
		}
	}
	if resolve {
		document, err := c.resolvedCompose(ctx, baseArgs, env, secrets)
		if err != nil {
			return fmt.Errorf("resolve external networks: %w", err)
		}
		networks = networkNames(document)
	}
	for _, network := range networks {
		if containsDockerSecret(network, secrets) {
			return errors.New("external network name must not contain a declared secret")
		}
		err := c.docker(ctx, []string{"network", "inspect", network}, nil, true, secrets)
		if err == nil {
			continue
		}
		fmt.Fprintf(c.Out, "Creating network: %s\n", network)
		if err := c.docker(ctx, []string{"network", "create", "--driver", "bridge", network},
			nil, false, secrets); err != nil {
			return err
		}
	}
	return nil
}

func externalNetworks(filename string) ([]string, error) {
	document, err := composeDocument(filename)
	if err != nil {
		return nil, err
	}
	return networkNames(document), nil
}

func networkNames(document map[string]any) []string {
	networks, ok := document["networks"].(map[string]any)
	if !ok {
		return nil
	}
	var names []string
	for key, value := range networks {
		network, ok := value.(map[string]any)
		if !ok {
			continue
		}
		name, _ := network["name"].(string)
		switch external := network["external"].(type) {
		case bool:
			if external {
				if name == "" {
					name = key
				}
				names = append(names, name)
			}
		case map[string]any:
			if externalName, _ := external["name"].(string); externalName != "" {
				name = externalName
			}
			if name == "" {
				name = key
			}
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
