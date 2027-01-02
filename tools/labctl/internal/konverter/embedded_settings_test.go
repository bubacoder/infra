package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedKubernetesSettings(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"compose.yaml": `name: demo
services:
  app:
    image: example.invalid/app:1
    environment:
      OMITTED: ${UNSET_REQUIRED:?must not interpolate}
    volumes: ['./config:/etc/app']
    x-kubernetes:
      omitEnvironment: [OMITTED]
      configFiles:
        - target: /etc/app/settings.conf
          source: replacement.conf
      resources:
        requests: {cpu: 100m, memory: 128Mi}
        limits: {memory: 256Mi}
      access:
        automountServiceAccountToken: true
        permissions:
          - scope: cluster
            rules:
              - apiGroups: [""]
                resources: [pods]
                verbs: [get, list]
`,
		"config/settings.conf": "docker config",
		"replacement.conf":     "kubernetes config",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	options := Options{ComposeFile: filepath.Join(dir, "compose.yaml")}
	result, err := Convert(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"kubernetes config", "100m", "128Mi", "ClusterRole", "automountServiceAccountToken: true"} {
		if !bytes.Contains(result.Manifest, []byte(expected)) {
			t.Fatalf("manifest missing %q", expected)
		}
	}
	if bytes.Contains(result.Manifest, []byte("docker config")) || bytes.Contains(result.Manifest, []byte("OMITTED")) {
		t.Fatal("original config or omitted environment was rendered")
	}
}

func TestEmbeddedKubernetesSettingsRejectInvalid(t *testing.T) {
	for _, extension := range []string{
		"access: {automountServiceAccountToken: true, permissions: [{scope: cluster, rules: [{apiGroups: [''], resources: [secrets], verbs: [get]}]}]}",
		"resources: {requests: {memory: 2Gi}, limits: {memory: 1Gi}}",
		"resources: {unknown: true}",
		"configFiles: [{target: /etc/app/config, source: ../outside}]",
	} {
		t.Run(strings.Split(extension, ":")[0], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "compose.yaml")
			content := "services:\n  app:\n    image: example.invalid/app:1\n    x-kubernetes:\n      " + extension + "\n"
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Convert(context.Background(), Options{ComposeFile: path}); err == nil {
				t.Fatal("invalid Kubernetes setting accepted")
			}
		})
	}
}

func TestEmbeddedKubernetesSettingsRejectProfileConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, embedded, profile string
	}{
		{"resources", "resources: {limits: {memory: 1Gi}}", "resources:\n  app:\n    limits: {memory: 1Gi}\n"},
		{"omit", "omitEnvironment: [FOO]", "omitEnvironment:\n  app: [FOO]\n"},
		{"config", "configFiles: [{target: /etc/app/settings.conf, source: replacement.conf}]", "configFiles:\n  app:\n    - {target: /etc/app/settings.conf, source: replacement.conf}\n"},
		{"access", "access: {automountServiceAccountToken: true, permissions: [{scope: cluster, rules: [{apiGroups: [''], resources: [pods], verbs: [get]}]}]}", "access: access.yaml\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"compose.yaml":         "services:\n  app:\n    image: example.invalid/app:1\n    environment: {FOO: bar}\n    volumes: ['./config:/etc/app']\n    x-kubernetes:\n      " + tc.embedded + "\n",
				"profile.yaml":         "version: 1\n" + tc.profile,
				"converter.yaml":       "version: 1\nstackProfile: {file: profile.yaml, missing: error}\n",
				"access.yaml":          "version: 1\nservices:\n  app:\n    permissions:\n      - scope: cluster\n        rules:\n          - {apiGroups: [''], resources: [pods], verbs: [get]}\n",
				"config/settings.conf": "original",
				"replacement.conf":     "replacement",
			}
			for name, contents := range files {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Convert(context.Background(), Options{ComposeFile: filepath.Join(dir, "compose.yaml"), ConfigFiles: []string{filepath.Join(dir, "converter.yaml")}})
			if err == nil || !strings.Contains(err.Error(), "duplicate") {
				t.Fatalf("expected duplicate declaration error, got %v", err)
			}
		})
	}
}

func TestEmbeddedWorkloadOverride(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	content := `name: demo
services:
  app:
    image: example.invalid/app:1
    volumes: [/srv/data:/data]
    x-kubernetes:
      workload:
        omitWritableMounts: [/data]
`
	if err := os.WriteFile(compose, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Convert(context.Background(), Options{ComposeFile: compose})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(result.Manifest, []byte("/srv/data")) || bytes.Contains(result.Manifest, []byte("mountPath: /data")) {
		t.Fatal("omitted mount remains in manifest")
	}
	config := filepath.Join(dir, "converter.yaml")
	if err := os.WriteFile(config, []byte("version: 1\nworkloadOverrides:\n  app: {omitWritableMounts: [/data]}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = Convert(context.Background(), Options{ComposeFile: compose, ConfigFiles: []string{config}})
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate override error, got %v", err)
	}
}

func TestRemovedHomepageCatalogConfigIsRejected(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	config := filepath.Join(dir, "converter.yaml")
	if err := os.WriteFile(compose, []byte("name: demo\nservices:\n  app:\n    image: example.invalid/app:1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("version: 1\nhomepageCatalog: {directory: catalog, clusterUID: cluster}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Convert(context.Background(), Options{ComposeFile: compose, ConfigFiles: []string{config}}); err == nil {
		t.Fatal("removed catalog configuration must not be silently accepted")
	}
}
