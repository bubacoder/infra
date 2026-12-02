package labctl

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
)

// dockerRedactor keeps enough pending bytes to catch secrets split across
// writes. It filters exact values, not encodings or transformed credentials.
type dockerRedactor struct {
	output  io.Writer
	secrets [][]byte
	pending []byte
}

func newDockerRedactor(out io.Writer, values []string) *dockerRedactor {
	r := &dockerRedactor{output: out}
	for _, value := range values {
		if value != "" {
			r.secrets = append(r.secrets, []byte(value))
		}
	}
	slices.SortFunc(r.secrets, func(a, b []byte) int { return len(b) - len(a) })
	return r
}

func (r *dockerRedactor) Write(data []byte) (int, error) {
	r.pending = append(r.pending, data...)
	if err := r.drain(false); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (r *dockerRedactor) drain(final bool) error {
	var result bytes.Buffer
	for len(r.pending) > 0 {
		found := false
		wait := false
		for _, secret := range r.secrets {
			if !final && len(r.pending) < len(secret) && bytes.HasPrefix(secret, r.pending) {
				wait = true
				break
			}
			if bytes.HasPrefix(r.pending, secret) {
				result.WriteString("[REDACTED]")
				r.pending = r.pending[len(secret):]
				found = true
				break
			}
		}
		if wait {
			break
		}
		if !found {
			result.WriteByte(r.pending[0])
			r.pending = r.pending[1:]
		}
	}
	if result.Len() == 0 {
		return nil
	}
	n, err := r.output.Write(result.Bytes())
	if err == nil && n != result.Len() {
		return io.ErrShortWrite
	}
	return err
}

func redactDockerError(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	// Do not propagate subprocess diagnostics, which might contain transformed
	// or partial credentials that cannot be redacted reliably.
	if len(secrets) > 0 {
		return errors.New("Docker command failed; private diagnostics withheld")
	}
	return err
}

func containsDockerSecret(value string, secrets []string) bool {
	for _, secret := range secrets {
		if secret != "" && strings.Contains(value, secret) {
			return true
		}
	}
	return false
}
