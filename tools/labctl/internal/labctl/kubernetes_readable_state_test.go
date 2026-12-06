package labctl

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readableStateFixture(t *testing.T) (*kubernetesBackend, string) {
	t.Helper()
	b, _, root := archiveFixture(t)
	path := filepath.Join(root, "receipts", "tools", "demo.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(b.receipt)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	b.stateFile = path
	return b, path
}

func TestReadableStateLifecycle(t *testing.T) {
	c, commands, options := kubeFixture(t)
	for _, operation := range []string{"up", "down", "up"} {
		if err := c.KubernetesService(context.Background(), commands, operation, "tools/demo", options); err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
	}
	for _, path := range []string{filepath.Join(options.StateDir, "receipts", "tools", "demo.json"), catalogPath(options)} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadableStateRejectsUnsafeState(t *testing.T) {
	for _, name := range []string{"missing", "cluster", "duplicate", "receipt-mode", "receipt-symlink", "parent-mode"} {
		t.Run(name, func(t *testing.T) {
			b, path := readableStateFixture(t)
			switch name {
			case "missing":
				os.Remove(path)
			case "cluster":
				b.receipt.Cluster = "other"
				data, _ := json.Marshal(b.receipt)
				os.WriteFile(path, data, 0600)
			case "duplicate":
				os.WriteFile(path, []byte(`{"version":1,"version":1}`), 0600)
			case "receipt-mode":
				os.Chmod(path, 0644)
			case "receipt-symlink":
				os.Remove(path)
				os.Symlink(filepath.Join(b.options.StateDir, "other"), path)
			case "parent-mode":
				os.Chmod(filepath.Dir(path), 0755)
			}
			if err := b.loadReceipt("down", "tools/demo", "cluster"); err == nil {
				t.Fatal("unsafe state accepted")
			}
		})
	}
}

func TestReadableCompletedReceiptArchiveKeepsInode(t *testing.T) {
	b, readable := readableStateFixture(t)
	b.receipt.Uninstalling = true
	b.receipt.Uninstall = &uninstallJournal{Selected: map[string]bool{b.receipt.Resources[1].key(): true}, Completed: true, ArchiveID: "00112233445566778899aabbccddeeff"}
	data, _ := json.Marshal(b.receipt)
	if err := os.WriteFile(readable, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.loadReceipt("down", "tools/demo", "cluster"); err != nil {
		t.Fatal(err)
	}
	if err := b.archiveCompletedReceipt(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(b.options.StateDir, "history", hex.EncodeToString([]byte(b.receipt.Stack))+"-"+b.receipt.Uninstall.ArchiveID+".json")
	before, _ := os.Stat(archive)
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(readable)
	if os.SameFile(before, after) {
		t.Fatal("save modified the archived inode")
	}
}
