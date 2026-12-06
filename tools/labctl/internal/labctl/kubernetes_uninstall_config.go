package labctl

import (
	"context"
	"errors"
)

// UninstallConfig requires registration but never resolves conversion or secret inputs.
func (c *Controller) UninstallConfig(ctx context.Context, commands Commands, filename, stack string, target KubernetesOptions, confirm, deleteData bool) error {
	if _, _, err := splitStack(stack); err != nil {
		return err
	}
	entries, err := inspectionEntries(filename, "kubernetes", stack, target)
	if err != nil {
		return err
	}
	if len(entries) != 1 {
		return errors.New("uninstall requires one registered stack")
	}
	target.Kubeconfig, target.Context, target.StateDir = entries[0].kubernetes.Kubeconfig, entries[0].kubernetes.Context, entries[0].kubernetes.StateDir
	return c.KubernetesUninstall(ctx, commands, stack, target, confirm, deleteData)
}
