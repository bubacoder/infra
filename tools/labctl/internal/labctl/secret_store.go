//go:build linux

package labctl

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// SecretStore exposes declared credentials without exposing their file paths.
type SecretStore struct {
	base    string
	entries []SecretDeclaration
}

func OpenSecretStore(filename, backend string) (*SecretStore, error) {
	entries, err := SecretDeclarations(filename, backend)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(filepath.Dir(filename))
	if err != nil {
		return nil, errors.New("cannot resolve profile directory")
	}
	return &SecretStore{base: base, entries: entries}, nil
}

func (s *SecretStore) lookup(scope, name string) (SecretDeclaration, error) {
	var found *SecretDeclaration
	for _, entry := range s.entries {
		if entry.Scope == scope && entry.Name == name {
			if found != nil {
				return SecretDeclaration{}, errors.New("ambiguous secret declaration")
			}
			copy := entry
			found = &copy
		}
	}
	if found == nil {
		return SecretDeclaration{}, errors.New("secret is not declared in the selected scope")
	}
	return *found, nil
}

func (s *SecretStore) path(ref string) (string, error) {
	if ref == "~" || strings.HasPrefix(ref, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("cannot resolve secret source")
		}
		ref = filepath.Join(home, strings.TrimPrefix(ref, "~/"))
	}
	if !filepath.IsAbs(ref) {
		ref = filepath.Join(s.base, ref)
	}
	path, err := filepath.Abs(ref)
	if err != nil || path == "/" || strings.ContainsRune(path, 0) {
		return "", errors.New("invalid secret source")
	}
	return path, nil
}

// secretParent opens each directory without following symlinks. Newly created
// directories are owner-private. The caller owns the returned descriptor.
func secretParent(path string, create bool) (int, string, error) {
	parts := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	if len(parts) == 0 || parts[len(parts)-1] == "" {
		return -1, "", errors.New("invalid secret source")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, "", errors.New("cannot access secret directory")
	}
	for _, part := range parts[:len(parts)-1] {
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(openErr, unix.ENOENT) && create {
			if mkdirErr := unix.Mkdirat(fd, part, 0700); mkdirErr != nil && !errors.Is(mkdirErr, unix.EEXIST) {
				unix.Close(fd)
				return -1, "", errors.New("cannot create secret directory")
			}
			next, openErr = unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if openErr != nil {
			unix.Close(fd)
			return -1, "", errors.New("cannot access secret directory")
		}
		unix.Close(fd)
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}

func (s *SecretStore) Read(scope, name string) ([]byte, error) {
	entry, err := s.lookup(scope, name)
	if err != nil {
		return nil, err
	}
	return readSecretFile(entry.source, s.base)
}

func normalizeSecret(value []byte) ([]byte, error) {
	if len(value) > maxSecretFileBytes || !utf8.Valid(value) || bytes.IndexByte(value, 0) >= 0 {
		return nil, errors.New("invalid secret value")
	}
	if bytes.HasSuffix(value, []byte("\r\n")) {
		value = value[:len(value)-2]
	} else if bytes.HasSuffix(value, []byte("\n")) {
		value = value[:len(value)-1]
	}
	if len(value) == 0 {
		return nil, errors.New("secret value must not be empty")
	}
	return value, nil
}

// Put atomically replaces an existing private file only when replace is true.
func (s *SecretStore) Put(scope, name string, value []byte, replace bool) error {
	entry, err := s.lookup(scope, name)
	if err != nil {
		return err
	}
	if _, err = normalizeSecret(value); err != nil {
		return err
	}
	path, err := s.path(entry.source)
	if err != nil {
		return err
	}
	dir, leaf, err := secretParent(path, true)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err := unix.Flock(dir, unix.LOCK_EX); err != nil {
		return errors.New("cannot lock secret directory")
	}
	defer unix.Flock(dir, unix.LOCK_UN)
	var existing unix.Stat_t
	err = unix.Fstatat(dir, leaf, &existing, unix.AT_SYMLINK_NOFOLLOW)
	if err == nil {
		if !replace {
			return errors.New("secret already exists; use --replace")
		}
		if _, err := readSecretFile(path, "/"); err != nil {
			return errors.New("existing secret is unsafe")
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return errors.New("cannot inspect secret")
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return errors.New("cannot create temporary secret")
	}
	tmp := ".labctl-secret-" + hex.EncodeToString(random)
	fd, err := unix.Openat(dir, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errors.New("cannot create temporary secret")
	}
	file := os.NewFile(uintptr(fd), "secret")
	defer unix.Unlinkat(dir, tmp, 0)
	_, writeErr := file.Write(value)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return errors.New("cannot write secret")
	}
	flags := uint(0)
	if !replace {
		flags = unix.RENAME_NOREPLACE
	}
	if err := unix.Renameat2(dir, tmp, dir, leaf, flags); err != nil {
		return errors.New("cannot install secret")
	}
	if err := unix.Fsync(dir); err != nil {
		return errors.New("secret installed but directory sync failed")
	}
	return nil
}

func (s *SecretStore) Delete(scope, name string) error {
	entry, err := s.lookup(scope, name)
	if err != nil {
		return err
	}
	path, err := s.path(entry.source)
	if err != nil {
		return err
	}
	for _, other := range s.entries {
		if other.Scope == scope && other.Name == name && other.Kind == entry.Kind {
			continue
		}
		otherPath, err := s.path(other.source)
		if err != nil || otherPath == path {
			return errors.New("secret is shared or cannot be safely checked")
		}
	}
	dir, leaf, err := secretParent(path, false)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err := unix.Flock(dir, unix.LOCK_EX); err != nil {
		return errors.New("cannot lock secret directory")
	}
	defer unix.Flock(dir, unix.LOCK_UN)
	if _, err := readSecretFile(path, "/"); err != nil {
		return errors.New("existing secret is missing or unsafe")
	}
	if err := unix.Unlinkat(dir, leaf, 0); err != nil {
		return errors.New("cannot delete secret")
	}
	if err := unix.Fsync(dir); err != nil {
		return errors.New("secret deleted but directory sync failed")
	}
	return nil
}

// ReadSecretInput bounds input without echoing or logging credential bytes.
func ReadSecretInput(reader io.Reader) ([]byte, error) {
	value, err := io.ReadAll(io.LimitReader(reader, maxSecretFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read secret input")
	}
	if _, err := normalizeSecret(value); err != nil {
		return nil, err
	}
	return value, nil
}
