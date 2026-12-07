//go:build linux

package labctl

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const maxSecretFileBytes = 1 << 20

// readSecretFile applies labctl's credential-file contract. Filesystem errors
// are deliberately redacted: paths and secret bytes are never reported.
func readSecretFile(reference, base string) ([]byte, error) {
	bad := func() ([]byte, error) { return nil, errors.New("invalid or unsafe secret file") }
	if reference == "" || strings.ContainsRune(reference, 0) {
		return bad()
	}
	if reference == "~" || strings.HasPrefix(reference, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return bad()
		}
		if reference == "~" {
			reference = home
		} else {
			reference = filepath.Join(home, strings.TrimPrefix(reference, "~/"))
		}
	}
	if !filepath.IsAbs(reference) {
		reference = filepath.Join(base, reference)
	}
	path, err := filepath.Abs(reference)
	if err != nil || path == "/" {
		return bad()
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	dir, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return bad()
	}
	defer func() { _ = syscall.Close(dir) }()
	for _, part := range parts[:len(parts)-1] {
		next, err := syscall.Openat(dir, part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			return bad()
		}
		_ = syscall.Close(dir)
		dir = next
	}
	fd, err := syscall.Openat(dir, parts[len(parts)-1], syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return bad()
	}
	file := os.NewFile(uintptr(fd), "secret")
	defer file.Close()
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil || stat.Mode&syscall.S_IFMT != syscall.S_IFREG ||
		(stat.Mode&07777 != 0400 && stat.Mode&07777 != 0600) ||
		stat.Uid != uint32(os.Geteuid()) || stat.Size > maxSecretFileBytes {
		return bad()
	}
	content, err := io.ReadAll(io.LimitReader(file, maxSecretFileBytes+1))
	if err != nil || len(content) > maxSecretFileBytes || !utf8.Valid(content) {
		return bad()
	}
	// Remove one terminal line ending, preserving any preceding blank lines.
	if bytes.HasSuffix(content, []byte("\r\n")) {
		content = content[:len(content)-2]
	} else if bytes.HasSuffix(content, []byte("\n")) {
		content = content[:len(content)-1]
	}
	if len(content) == 0 || bytes.IndexByte(content, 0) >= 0 {
		return bad()
	}
	return content, nil
}
