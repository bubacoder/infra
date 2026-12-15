package compose

import (
	"context"
	"path/filepath"
	"testing"
)

func TestListEnvironmentUsesOnlyExplicitServiceContext(t *testing.T) {
	t.Setenv("AMBIENT_ONLY", "must-not-inherit")
	root := t.TempDir()
	cluster := filepath.Join(root, "cluster")
	put(t, filepath.Join(cluster, ".env.worker"), "SERVICE_VALUE=worker-context\n")
	filename := filepath.Join(root, "compose.yaml")
	put(t, filename, "services:\n  worker:\n    image: busybox:1.37.0\n    environment: [SERVICE_VALUE, AMBIENT_ONLY, EXPLICIT, 'EMPTY=', 'WITH_EQUALS=a=b']\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: cluster, Environment: map[string]string{"EXPLICIT": "cli-context"}, AllowUnsupported: true})
	if err != nil {
		t.Fatal(err)
	}
	env := bundle.Project.Services["worker"].Environment
	for key, want := range map[string]string{"SERVICE_VALUE": "worker-context", "EXPLICIT": "cli-context", "EMPTY": "", "WITH_EQUALS": "a=b"} {
		if env[key] == nil || *env[key] != want {
			t.Fatalf("wrong explicit inheritance or list decoding for %s", key)
		}
	}
	if env["AMBIENT_ONLY"] != nil {
		t.Fatal("loader consulted ambient process environment")
	}
	if len(bundle.Metadata.Diagnostics) != 0 {
		t.Fatal("partial mode must not omit now-supported environment fields")
	}
}
