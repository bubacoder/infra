// Package regularfile reads regular files without blocking on FIFO opens.
package regularfile

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// Read follows symlinks, preserves open errors, and rejects non-regular files.
// A regular-file read itself is not necessarily interruptible by context.
func Read(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read", Path: path, Err: fmt.Errorf("input must be a regular file")}
	}
	return io.ReadAll(f)
}
