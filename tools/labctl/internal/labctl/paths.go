package labctl

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Controller) hostConfigDir() string {
	return filepath.Join(c.DockerConfig, c.Hostname)
}

func (c *Controller) createLocalhostLink(configDir string) {
	hostnameDir := filepath.Join(configDir, c.Hostname)
	info, err := os.Stat(hostnameDir)
	if err != nil || !info.IsDir() {
		return
	}
	link := filepath.Join(configDir, "localhost")
	info, err = os.Lstat(link)
	if err == nil && info.Mode()&os.ModeSymlink == 0 {
		fmt.Fprintf(c.Err, "Error: %s exists but is not a symlink. Cannot create link.\n", link)
		return
	}
	if err == nil {
		if err := os.Remove(link); err != nil {
			fmt.Fprintf(c.Err, "Error removing %s: %v\n", link, err)
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(c.Err, "Error inspecting %s: %v\n", link, err)
		return
	}
	if err := os.Symlink(c.Hostname+"/", link); err != nil {
		fmt.Fprintf(c.Err, "Error creating localhost symlink: %v\n", err)
	}
}

func splitStack(stack string) (string, string, error) {
	parts := strings.Split(filepath.ToSlash(stack), "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" {
		return "", "", fmt.Errorf(
			"service name must be category/name or category/subcategory/name",
		)
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", "", fmt.Errorf("service name contains an invalid path component")
		}
	}
	return filepath.Join(parts[:len(parts)-1]...), parts[len(parts)-1], nil
}
