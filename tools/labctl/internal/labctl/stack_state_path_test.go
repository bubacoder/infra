package labctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadableStackStatePath(t *testing.T) {
	root := t.TempDir()
	for _, stack := range []string{"ai/model", "ai/model/nested_service", "ai/model-v2"} {
		got, err := readableStackStatePath(root, stack)
		if err != nil {
			t.Fatalf("%s: %v", stack, err)
		}
		want := filepath.Join(root, filepath.FromSlash(stack)+".json")
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	for _, stack := range []string{"single", "../foo", "a/../b", "/a/b", "a//b", "a/b/", "a/./b", `a\b/c`, "a/receipt.json", "a/CON", "a/con", "a/lpt1", "a/.hidden", "a/B"} {
		if _, err := readableStackStatePath(root, stack); err == nil {
			t.Errorf("accepted %q", stack)
		}
	}
	if _, err := readableStackStatePath(filepath.Join(root, "x", "..")+string(filepath.Separator), "a/b"); err == nil {
		t.Error("accepted unclean root")
	}
}

func TestReadableStackStatePathCollisions(t *testing.T) {
	root := t.TempDir()
	parent, err := readableStackStatePath(root, "a/b")
	if err != nil {
		t.Fatal(err)
	}
	child, err := readableStackStatePath(root, "a/b/c")
	if err != nil {
		t.Fatal(err)
	}
	if parent == child || filepath.Dir(parent) == child || parent == filepath.Dir(child) {
		t.Fatalf("colliding paths %q and %q", parent, child)
	}
	if err := os.MkdirAll(filepath.Dir(child), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readableStackStatePath(root, "a/b/c"); err != nil {
		t.Fatal(err)
	}
}

func TestReadableStackStatePathRejectsSymlinksAndNonDirectories(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := readableStackStatePath(root, "link/service"); err == nil {
		t.Error("accepted symlink ancestor")
	}
	if _, err := readableStackStatePath(filepath.Join(root, "link"), "a/b"); err == nil {
		t.Error("accepted symlink root")
	}
	dir := filepath.Join(root, "a")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing"), filepath.Join(dir, "b.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := readableStackStatePath(root, "a/b"); err == nil {
		t.Error("accepted dangling receipt symlink")
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readableStackStatePath(root, "file/service"); err == nil {
		t.Error("accepted file ancestor")
	}
}
