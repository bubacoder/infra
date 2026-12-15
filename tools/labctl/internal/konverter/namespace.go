package konverter

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// namespaceFromComposePath resolves symlinks before enforcing the root boundary.
func namespaceFromComposePath(root, composePath, project string) (string, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	composePath, err = filepath.EvalSymlinks(composePath)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(filepath.Dir(composePath))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, dir)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("Compose file must be inside a stack directory under namespaceRoot")
	}
	parts := strings.Split(relative, string(filepath.Separator))
	if parts[len(parts)-1] != project {
		return "", fmt.Errorf("Compose project name must match its stack directory for namespace derivation")
	}
	for _, part := range parts {
		if len(validation.IsDNS1123Label(part)) != 0 {
			return "", fmt.Errorf("namespace path components must be Kubernetes DNS labels")
		}
	}
	namespace := strings.Join(parts, "-")
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return "", fmt.Errorf("derived namespace must be a valid Kubernetes DNS label")
	}
	// Hyphens may occur both inside components and between them. Refuse a
	// matching directory even if it is not currently a Compose stack; this is
	// conservative and avoids inspecting unrelated application files.
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() || path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		joined := strings.ReplaceAll(rel, string(filepath.Separator), "-")
		if joined == namespace && path != dir {
			return fmt.Errorf("derived namespace is ambiguous with another directory under namespaceRoot")
		}
		if joined != namespace && !strings.HasPrefix(namespace, joined+"-") {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return namespace, nil
}
