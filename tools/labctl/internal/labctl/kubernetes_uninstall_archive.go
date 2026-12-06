package labctl

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
)

// The active receipt remains in place. A hard link gives the archive an
// independently named, immutable inode when a later save atomically replaces
// the active path. The stack lock must be held by the caller.
func (b *kubernetesBackend) archiveCompletedReceipt() error {
	if !validUninstallJournal(b.receipt) || b.receipt.Uninstall == nil || !b.receipt.Uninstall.Completed {
		return errors.New("receipt is not a completed uninstall")
	}
	dir := filepath.Join(b.options.StateDir, "history")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("history directory must be real and private")
	}
	if err := syncDirectory(b.options.StateDir); err != nil {
		return err
	}
	active, err := b.validatedCompletedReceiptFile(b.stateFile)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, hex.EncodeToString([]byte(b.receipt.Stack))+"-"+b.receipt.Uninstall.ArchiveID+".json")
	if err := os.Link(b.stateFile, path); err != nil && !os.IsExist(err) {
		return fmt.Errorf("cannot archive completed receipt; preserve state: %w", err)
	}
	archive, err := b.validatedCompletedReceiptFile(path)
	if err != nil || !os.SameFile(active, archive) {
		return errors.New("archive collision or changed receipt; preserve recovery files")
	}
	// Recheck the active link after linking; a replacement must never be treated
	// as archived. Never delete either path on failure.
	current, err := b.validatedCompletedReceiptFile(b.stateFile)
	if err != nil || !os.SameFile(current, archive) {
		return errors.New("active receipt changed during archival; preserve recovery files")
	}
	return syncDirectory(dir)
}

func (b *kubernetesBackend) validatedCompletedReceiptFile(path string) (os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > catalogRecordLimit {
		return nil, errors.New("receipt must be a private bounded regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, catalogRecordLimit+1))
	if err != nil || len(data) > catalogRecordLimit {
		return nil, errors.New("cannot read completed receipt")
	}
	var receipt stackReceipt
	if strictCatalogJSON(data, &receipt) != nil || !reflect.DeepEqual(receipt, b.receipt) {
		return nil, errors.New("completed receipt changed; preserve recovery files")
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		return nil, errors.New("completed receipt path changed; preserve recovery files")
	}
	return info, nil
}

func (b *kubernetesBackend) prepareReinstall(ctx context.Context) error {
	// Require the existing archive; do not infer completion from an orphaned
	// history file or create an archive during a later up.
	if !validUninstallJournal(b.receipt) || b.receipt.Uninstall == nil || !b.receipt.Uninstall.Completed {
		return errors.New("uninstall not completed; preserve receipt")
	}
	dir := filepath.Join(b.options.StateDir, "history")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("completed receipt archive unavailable")
	}
	path := filepath.Join(dir, hex.EncodeToString([]byte(b.receipt.Stack))+"-"+b.receipt.Uninstall.ArchiveID+".json")
	active, err := b.validatedCompletedReceiptFile(b.stateFile)
	if err != nil {
		return err
	}
	archive, err := b.validatedCompletedReceiptFile(path)
	if err != nil || !os.SameFile(active, archive) {
		return errors.New("completed receipt archive does not match active receipt")
	}
	if err := syncDirectory(dir); err != nil {
		return err
	}
	catalog, err := b.checkCatalogDestination()
	if err != nil {
		return err
	}
	if catalog != nil {
		return errors.New("catalog still exists for completed uninstall; preserve receipt")
	}
	retained := map[string]resourceRecord{}
	for _, r := range b.receipt.Resources {
		object, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if uninstallSelected(r, b.receipt.Uninstall.DeleteData) {
			if object != nil {
				return fmt.Errorf("%s reappeared after uninstall; refusing adoption", r.key())
			}
			continue
		}
		if object == nil || r.UID == "" {
			return fmt.Errorf("%s retained identity unavailable", r.key())
		}
		if err := b.verify(r, object); err != nil {
			return err
		}
		retained[r.key()] = r
	}
	// Preserve the owner for create-only retained PVCs; identity checks above
	// and in start prevent that token from authorizing adoption of other objects.
	b.receipt = stackReceipt{Version: 1, Stack: b.receipt.Stack, Cluster: b.receipt.Cluster, Owner: b.receipt.Owner}
	b.retained = retained
	b.reinstall = true
	b.fresh = true
	return nil
}
