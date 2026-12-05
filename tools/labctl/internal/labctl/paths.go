package labctl

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Controller) hostConfigDir() string {
	return filepath.Join(c.ProfilesDir, c.Hostname)
}

func (c *Controller) createLocalhostLink(configDir string) error {
	hostnameDir := filepath.Join(configDir, c.Hostname)
	info, err := os.Stat(hostnameDir)
	if err != nil || !info.IsDir() {
		return errors.New("local Compose profile directory not found")
	}
	link := filepath.Join(configDir, "localhost")
	info, err = os.Lstat(link)
	if err == nil && info.Mode()&os.ModeSymlink == 0 {
		return errors.New("localhost profile exists but is not a symlink")
	}
	if err == nil {
		target, err := os.Readlink(link)
		if err != nil || (target != c.Hostname && target != c.Hostname+"/") {
			return errors.New("localhost profile points elsewhere; preserve and inspect it")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot inspect localhost profile")
	}
	if err := os.Symlink(c.Hostname+"/", link); err != nil {
		return errors.New("cannot create localhost profile alias")
	}
	return nil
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
