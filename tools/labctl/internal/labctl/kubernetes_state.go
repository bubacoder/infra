package labctl

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type stackReceipt struct {
	Version      int               `json:"version"`
	Stack        string            `json:"stack"`
	Cluster      string            `json:"clusterUID"`
	Owner        string            `json:"owner"`
	Resources    []resourceRecord  `json:"resources"`
	Uninstalling bool              `json:"uninstalling,omitempty"`
	Uninstall    *uninstallJournal `json:"uninstall,omitempty"`
}

type uninstallJournal struct {
	DeleteData    bool            `json:"deleteData"`
	Selected      map[string]bool `json:"selected"`
	Redeploy      bool            `json:"redeploy,omitempty"`
	DesiredDigest string          `json:"desiredDigest,omitempty"`
	Completed     bool            `json:"completed,omitempty"`
	ArchiveID     string          `json:"archiveID,omitempty"`
}

// lockStack establishes private recovery state before any target or cluster read.
// The caller removes the returned lock on normal return, never the receipt.
func (b *kubernetesBackend) lockStack(stack string) (string, error) {
	if err := os.MkdirAll(b.options.StateDir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(b.options.StateDir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("--state-dir must be a real private directory (mode 0700)")
	}
	if err := syncStateAncestors(b.options.StateDir, syncDirectory); err != nil {
		return "", fmt.Errorf("cannot sync state directory ancestry; preserve recovery state: %w", err)
	}
	// Encoding the stack avoids path traversal and separator collisions.
	key := hex.EncodeToString([]byte(stack))
	lock := filepath.Join(b.options.StateDir, key+".json.lock")
	b.stateFile, err = readableStackStatePath(filepath.Join(b.options.StateDir, "receipts"), stack)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", fmt.Errorf("cannot lock stack state (retain and investigate any existing lock): %w", err)
	}
	_ = f.Close()
	return lock, nil
}

// Sync every ancestor, including on retries: an existing directory may have
// been created by an earlier invocation whose sync failed or was interrupted.
func syncStateAncestors(path string, syncDir func(string) error) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Follow each link one component at a time: EvalSymlinks on only the
	// complete path loses intermediate directories containing nested links.
	starts := []string{path}
	dir := string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(path, dir), dir)
	links := 0
	for len(parts) != 0 {
		part := parts[0]
		parts = parts[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			dir = filepath.Dir(dir)
			continue
		}
		next := filepath.Join(dir, part)
		info, err := os.Lstat(next)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > 255 {
				return errors.New("too many state directory symlinks")
			}
			starts = append(starts, dir)
			target, err := os.Readlink(next)
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) {
				dir = string(filepath.Separator)
			}
			parts = append(strings.Split(target, string(filepath.Separator)), parts...)
			continue
		}
		if !info.IsDir() {
			return errors.New("state directory ancestor is not a directory")
		}
		dir = next
		starts = append(starts, dir)
	}
	starts = append(starts, dir)
	seen := map[string]bool{}
	for _, start := range starts {
		for dir := start; ; dir = filepath.Dir(dir) {
			if !seen[dir] {
				if err := syncDir(dir); err != nil {
					return err
				}
				seen[dir] = true
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	return nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	err = dir.Sync()
	closeErr := dir.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (b *kubernetesBackend) loadReceipt(operation, stack, cluster string) error {
	data, err := readPrivateStateFile(b.options.StateDir, b.stateFile)
	if err == nil {
		if strictStateJSON(data, &b.receipt) != nil || b.receipt.Version != 1 ||
			b.receipt.Stack != stack || b.receipt.Cluster != cluster ||
			b.receipt.Owner == "" || !validReceiptResources(b.receipt.Resources) ||
			!validUninstallJournal(b.receipt) {
			return errors.New("invalid stack receipt or target cluster mismatch; preserve recovery state")
		}
	} else if errors.Is(err, os.ErrNotExist) && operation == "up" {
		token := make([]byte, 16)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		b.receipt = stackReceipt{Version: 1, Stack: stack, Cluster: cluster, Owner: hex.EncodeToString(token)}
		b.fresh = true
	} else {
		return fmt.Errorf("cannot load stack receipt: %w", err)
	}
	return nil
}

func validReceiptResources(resources []resourceRecord) bool {
	namespace, workloads := "", 0
	seen := map[string]bool{}
	for _, r := range resources {
		if !allowedResource(r) || r.Name == "" || strings.ContainsAny(r.Name, "/\\") || seen[r.key()] {
			return false
		}
		seen[r.key()] = true
		if r.Kind == "Namespace" {
			if namespace != "" || r.Namespace != "" || r.Name == "default" || strings.HasPrefix(r.Name, "kube-") {
				return false
			}
			namespace = r.Name
		}
		if r.workload() {
			workloads++
		}
	}
	for _, r := range resources {
		if !clusterScopedResource(r) && r.Namespace != namespace {
			return false
		}
		if clusterScopedResource(r) && r.Namespace != "" {
			return false
		}
	}
	return namespace != "" && workloads > 0
}

func (b *kubernetesBackend) save() error {
	if _, err := privateStatePath(b.options.StateDir, b.stateFile, true); err != nil {
		return err
	}
	data, err := json.MarshalIndent(b.receipt, "", "  ")
	if err != nil {
		return err
	}
	if len(data)+1 > stateRecordLimit {
		return errors.New("receipt exceeds 1 MiB; preserve existing recovery state")
	}
	f, err := os.CreateTemp(filepath.Dir(b.stateFile), ".receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), b.stateFile); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(b.stateFile))
}

// Persist each verified identity immediately so interrupted writes remain recoverable.
func (b *kubernetesBackend) saveResourceUID(r resourceRecord, uid string) error {
	for i := range b.receipt.Resources {
		if b.receipt.Resources[i].key() == r.key() {
			b.receipt.Resources[i].UID = uid
		}
	}
	return b.save()
}
