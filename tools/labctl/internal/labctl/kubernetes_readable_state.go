package labctl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// privateStatePath checks every component below the private state root. Missing
// Directories are created only when requested by a state writer.
// The stack lock and exclusive control of the private state directory are
// required throughout: these pathname checks are not a defense against a
// concurrent process with write access to that directory.
func privateStatePath(root, path string, createDirs bool) (bool, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, errors.New("invalid private state path")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	current := root
	missing := false
	for i, part := range parts {
		current = filepath.Join(current, part)
		if missing {
			continue
		}
		info, err := os.Lstat(current)
		if os.IsNotExist(err) && createDirs && i < len(parts)-1 {
			if err = os.Mkdir(current, 0700); err != nil && !os.IsExist(err) {
				return false, err
			}
			if err = syncDirectory(filepath.Dir(current)); err != nil {
				return false, err
			}
			info, err = os.Lstat(current)
		}
		if os.IsNotExist(err) {
			missing = true
			continue
		}
		if err != nil {
			return false, err
		}
		if info.Mode().Perm()&0077 != 0 || (i < len(parts)-1 && !info.IsDir()) ||
			(i == len(parts)-1 && !info.Mode().IsRegular()) {
			return false, fmt.Errorf("unsafe private state path %s", current)
		}
	}
	return !missing, nil
}

func readPrivateStateFile(root, path string) ([]byte, error) {
	exists, err := privateStatePath(root, path, false)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > catalogRecordLimit {
		return nil, errors.New("state must be a private bounded regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, catalogRecordLimit+1))
	if err != nil || len(data) > catalogRecordLimit {
		return nil, errors.New("cannot read bounded state")
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return nil, errors.New("state path changed during inspection")
	}
	return data, nil
}
