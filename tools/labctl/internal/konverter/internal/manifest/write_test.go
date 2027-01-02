package manifest

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestEncode(t *testing.T) {
	objects := []runtime.Object{&corev1.Namespace{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"}, ObjectMeta: metav1.ObjectMeta{Name: "example"}}}
	first, err := Encode(append(objects, objects...))
	if err != nil || bytes.Count(first, []byte("---\n")) != 1 {
		t.Fatalf("unexpected encoding %s: %v", first, err)
	}
	second, err := Encode(append(objects, objects...))
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("serialization must be deterministic")
	}
	if _, err := Encode([]runtime.Object{nil}); err == nil {
		t.Fatal("nil object should fail encoding")
	}
}

func TestAtomicWriteAndModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.yaml")
	if err := WriteAtomic(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("new manifests must be private")
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(link, []byte("second")); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(path)
	info, _ = os.Stat(path)
	linkInfo, _ := os.Lstat(link)
	if string(content) != "second" || info.Mode().Perm() != 0o640 || linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatal("replacement must preserve permissions and follow existing symlinks")
	}
	files, _ := filepath.Glob(filepath.Join(dir, ".konverter-*.tmp"))
	if len(files) != 0 {
		t.Fatal("temporary files leaked")
	}
}

func TestWriteFailures(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{dir, filepath.Join(dir, "missing", "output.yaml")} {
		if err := WriteAtomic(path, []byte("new")); err == nil {
			t.Fatalf("expected failure writing %s", path)
		}
	}
	// /proc is unwritable even when tests run as root.
	if _, err := os.Stat("/proc/version"); err == nil {
		if err := WriteAtomic("/proc/version", []byte("must not replace")); err == nil {
			t.Fatal("expected unwritable filesystem error")
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, ".konverter-*.tmp"))
	if len(files) != 0 {
		t.Fatal("temporary files leaked")
	}
}

func TestFailedReplacementPreservesOutputAndCleansTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.yaml")
	if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected rename failure")
	err := writeAtomic(path, []byte("replacement"), func(source, destination string) error {
		if _, err := os.Stat(source); err != nil || destination != path {
			t.Fatal("replacement must happen after the temporary file has been written")
		}
		return injected
	})
	if !errors.Is(err, injected) {
		t.Fatalf("lost write error: %v", err)
	}
	content, _ := os.ReadFile(path)
	files, _ := filepath.Glob(filepath.Join(dir, ".konverter-*.tmp"))
	if string(content) != "existing" || len(files) != 0 {
		t.Fatal("failed replacement changed output or leaked a temporary file")
	}
}
