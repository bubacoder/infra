package labctl

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSaveRejectsOversizedReceiptWithoutReplacingState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "receipt.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	b := &kubernetesBackend{options: KubernetesOptions{StateDir: dir}, stateFile: path,
		receipt: stackReceipt{Stack: strings.Repeat("x", catalogRecordLimit)}}
	if err := b.save(); err == nil {
		t.Fatal("oversized receipt accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatal("oversized save changed existing recovery data")
	}
}

func TestSyncStateAncestorsRetryPreservesRecoveryData(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "new", "nested", "state")
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(state, "receipt.json")
	if err := os.WriteFile(receipt, []byte("recovery"), 0600); err != nil {
		t.Fatal(err)
	}
	var visited []string
	failure := errors.New("sync failed")
	err := syncStateAncestors(state, func(path string) error {
		visited = append(visited, path)
		if path == filepath.Join(root, "new") {
			return failure
		}
		return nil
	})
	if !errors.Is(err, failure) {
		t.Fatalf("sync failure not propagated: %v", err)
	}
	data, err := os.ReadFile(receipt)
	if err != nil || string(data) != "recovery" {
		t.Fatal("sync failure changed recovery data")
	}
	visited = nil
	if err := syncStateAncestors(state, func(path string) error {
		visited = append(visited, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{state, filepath.Dir(state), filepath.Join(root, "new"), root, string(filepath.Separator)} {
		if !slices.Contains(visited, path) {
			t.Fatalf("retry omitted ancestor %s", path)
		}
	}
}

func TestSyncStateAncestorsFollowsAncestorSymlink(t *testing.T) {
	root := t.TempDir()
	physical := filepath.Join(root, "physical", "state")
	if err := os.MkdirAll(physical, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(physical), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	lexical := filepath.Join(root, "link", "state")
	var visited []string
	if err := syncStateAncestors(lexical, func(path string) error {
		visited = append(visited, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{lexical, filepath.Join(root, "link"), physical, filepath.Dir(physical), root} {
		if !slices.Contains(visited, path) {
			t.Fatalf("symlink ancestry omitted %s", path)
		}
	}
}

func TestSyncStateAncestorsFollowsNestedSymlinkTargets(t *testing.T) {
	root := t.TempDir()
	middle := filepath.Join(root, "middle")
	final := filepath.Join(root, "final", "state")
	for _, path := range []string{middle, final} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../final", filepath.Join(middle, "second")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(middle, "second"), filepath.Join(root, "first")); err != nil {
		t.Fatal(err)
	}
	var visited []string
	if err := syncStateAncestors(filepath.Join(root, "first", "state"), func(path string) error {
		visited = append(visited, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(visited, middle) || !slices.Contains(visited, final) {
		t.Fatalf("nested symlink ancestry not synced: %v", visited)
	}
}
