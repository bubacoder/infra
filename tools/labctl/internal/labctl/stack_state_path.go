package labctl

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// readableStackStatePath uses a JSON file for each stack; components cannot
// contain dots, so a stack can also be the category of another stack. It only
// inspects paths; it neither creates nor migrates state.
//
// The no-symlink check is a point-in-time inspection, not protection against
// concurrent filesystem changes. Callers must hold the stack lock.
func readableStackStatePath(root, stack string) (string, error) {
	if _, _, err := splitStack(stack); err != nil {
		return "", err
	}
	for _, part := range strings.Split(stack, "/") {
		// Restrict components to portable, unambiguous lowercase names. In
		// particular, dots and separators cannot alias reserved state files.
		for i, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '-' || c == '_')) {
				return "", fmt.Errorf("invalid stack path component %q", part)
			}
		}
		switch part {
		case "con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9",
			"lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
			return "", fmt.Errorf("reserved stack path component %q", part)
		}
	}
	if root == "" || filepath.Clean(root) != root {
		return "", errors.New("state root must be a nonempty clean path")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(absolute, filepath.FromSlash(stack)+".json")
	// Ancestors above the state directory may be symlinks, but neither the
	// state directory itself nor anything inside it may be one.
	stateRoot := filepath.Dir(absolute)
	if info, err := os.Lstat(stateRoot); err != nil {
		return "", err
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("state directory must be real")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(stateRoot))
	if err != nil {
		return "", err
	}
	checkPath := filepath.Join(parent, filepath.Base(stateRoot), filepath.Base(absolute), filepath.FromSlash(stack)+".json")
	current := string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(checkPath, current), current)
	missing := false
	for i, part := range parts {
		current = filepath.Join(current, part)
		if missing {
			continue
		}
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			missing = true
			continue
		}
		if err != nil {
			return "", fmt.Errorf("inspect state path: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("state path contains symlink: %s", current)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("state path ancestor is not a directory: %s", current)
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", fmt.Errorf("state receipt is not a regular file: %s", current)
		}
	}
	return path, nil
}
