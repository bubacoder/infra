// Package manifest serializes typed resources and safely replaces output files.
package manifest

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteAtomic never truncates the destination and removes its temporary file on
// every failure. Existing symlinks are followed.
func WriteAtomic(filename string, content []byte) error {
	return writeAtomic(filename, content, os.Rename)
}

func writeAtomic(filename string, content []byte, replace func(string, string) error) error {
	if info, err := os.Lstat(filename); err == nil && info.Mode()&os.ModeSymlink != 0 {
		filename, err = filepath.EvalSymlinks(filename)
		if err != nil {
			return err
		}
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(filename); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("output is not a regular file: %s", filename)
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(filename), ".konverter-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(content); err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return replace(file.Name(), filename)
}
