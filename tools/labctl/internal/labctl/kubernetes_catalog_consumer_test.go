package labctl

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func catalogConsumerFixture(digest, cluster string) string {
	s := strings.ReplaceAll(generatedFixture, "tools-demo", "consumer-test")
	return strings.Replace(s, "  name: demo\n  namespace: consumer-test\nspec:\n  replicas:",
		"  name: demo\n  namespace: consumer-test\n  annotations:\n    konverter.homepage/catalog-source: \""+digest+"\"\n    konverter.homepage/catalog-cluster: "+cluster+"\nspec:\n  replicas:", 1)
}

func TestCatalogConsumerSourceChecks(t *testing.T) {
	for _, failure := range []string{"none", "missing", "missing-receipt", "record-alias", "receipt-alias", "uid", "owner", "descriptor", "expressions", "digest", "cluster"} {
		t.Run(failure, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = catalogFixture()
			invokeKube(t, c, f, o, "up")
			data, _ := os.ReadFile(catalogPath(o))
			var record catalogRecord
			json.Unmarshal(data, &record)
			digest := publishedCatalogDigest(map[string]catalogRecord{filepath.Base(catalogPath(o)): record})
			if failure == "missing-receipt" {
				os.Remove(filepath.Join(o.StateDir, filepath.Base(catalogPath(o))))
			}
			if failure == "record-alias" || failure == "receipt-alias" {
				path := catalogPath(o)
				if failure == "receipt-alias" {
					path = filepath.Join(o.StateDir, filepath.Base(path))
				}
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				changed := strings.Replace(string(content), `"apiVersion"`, `"ApiVersion"`, 1)
				if changed == string(content) {
					t.Fatal("fixture missing apiVersion")
				}
				if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cluster := "cluster-one"
			for _, obj := range f.objects {
				if reference(obj).workload() {
					switch failure {
					case "missing":
						delete(f.objects, reference(obj).key())
					case "uid":
						obj.metadata()["uid"] = "foreign"
					case "owner":
						obj.metadata()["labels"].(map[string]any)[ownerLabel] = "foreign"
					case "descriptor":
						obj.metadata()["annotations"].(map[string]any)[catalogAnnotation] = strings.Replace(catalogDescriptor, "Database test", "Changed test", 1)
					case "expressions":
						obj["spec"].(map[string]any)["selector"].(map[string]any)["matchExpressions"] = []any{map[string]any{"key": "extra", "operator": "Exists"}}
					}
				}
			}
			if failure == "digest" {
				digest = strings.Repeat("0", 64)
			}
			if failure == "cluster" {
				cluster = "foreign"
			}
			f.generated = catalogConsumerFixture(digest, cluster)
			before := len(f.objects)
			err := c.KubernetesService(context.Background(), f, "up", "core/homepage", o)
			if failure == "none" {
				if err != nil {
					t.Fatal(err)
				}
				// Empty consumer publication is excluded from the source digest.
				if err := c.KubernetesService(context.Background(), f, "up", "core/homepage", o); err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil {
					t.Fatal("stale/foreign source accepted")
				}
				if len(f.objects) != before {
					t.Fatal("source failure caused consumer writes")
				}
			}
		})
	}
}

func TestCatalogSourceNamesLimits(t *testing.T) {
	for _, tc := range []struct {
		name               string
		records, temporary int
		unknown, wantError bool
	}{
		{"limit with temporary files", 256, 256, false, false},
		{"too many records", 257, 0, false, true},
		{"scan bound", 256, 257, false, true},
		{"unknown file", 0, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for i := 0; i < tc.records; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%04x.json", i)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < tc.temporary; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf(".catalog-%d", i)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.unknown {
				if err := os.WriteFile(filepath.Join(dir, "unknown"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			names, err := catalogSourceNames(root)
			if (err != nil) != tc.wantError {
				t.Fatalf("catalogSourceNames() error = %v", err)
			}
			if err == nil && len(names) != tc.records {
				t.Fatalf("got %d records, want %d", len(names), tc.records)
			}
		})
	}
}

func TestRealCatalogConsumerMergeAndRollout(t *testing.T) {
	binary := realKonverterBinary(t)
	c, f, o := kubeFixture(t)
	worker := filepath.Join(c.DockerStacks, "tools", "worker", "worker.yaml")
	writeFile(t, worker, `name: worker
services:
  worker:
    image: example.invalid/worker:1
    restart: always
    labels:
      homepage.group: Storage
      homepage.name: Database test
`)
	home := filepath.Join(c.DockerStacks, "core", "homepage")
	writeFile(t, filepath.Join(home, "homepage.yaml"), "name: homepage\nservices:\n  homepage:\n    image: example.invalid/dashboard:1\n    restart: always\n    volumes: ['./config:/app/config']\n")
	writeFile(t, filepath.Join(home, "config", "services.yaml"), "- Connections:\n    - Router:\n        href: https://router.example.invalid/\n")
	writeFile(t, filepath.Join(home, "kubernetes.yaml"), "version: 1\ncatalog:\n  service: homepage\n  target: /app/config/services.yaml\n  merge: true\n  rolloutOnChange: true\n")
	quotedRoot, _ := json.Marshal(c.DockerStacks)
	quotedCatalog, _ := json.Marshal(filepath.Join(o.StateDir, "catalog"))
	config := filepath.Join(c.Root, "common.yaml")
	writeFile(t, config, "version: 1\nhomepageDiscovery: true\nnamespaceRoot: "+string(quotedRoot)+"\nstackProfile:\n  file: kubernetes.yaml\n  missing: ignore\nhomepageCatalog:\n  directory: "+string(quotedCatalog)+"\n  clusterUID: cluster-one\n")
	o.ConverterConfigs = []string{config}
	commands := &realConversion{fake: f, binary: binary}
	up := func(stack string) {
		t.Helper()
		if err := c.KubernetesService(context.Background(), commands, "up", stack, o); err != nil {
			t.Fatal(err)
		}
	}
	checksum := func() string {
		t.Helper()
		for _, obj := range f.objects {
			r := reference(obj)
			if r.workload() && r.Namespace == "core-homepage" {
				spec := obj["spec"].(map[string]any)
				template := spec["template"].(map[string]any)
				meta := template["metadata"].(map[string]any)
				annotations := meta["annotations"].(map[string]any)
				return text(annotations, "konverter.homepage/config-checksum")
			}
		}
		t.Fatal("consumer Deployment absent")
		return ""
	}
	up("tools/worker")
	up("core/homepage")
	first := checksum()
	if first == "" {
		t.Fatal("missing config checksum")
	}
	found := false
	for _, obj := range f.objects {
		if reference(obj).Kind == "ConfigMap" {
			data := obj["data"].(map[string]any)
			s, _ := data["services.yaml"].(string)
			found = strings.Contains(s, "Connections:") && strings.Contains(s, "Database test:")
		}
	}
	if !found {
		t.Fatal("catalog did not preserve/merge configured services")
	}
	up("core/homepage")
	if checksum() != first {
		t.Fatal("stable refresh changed checksum")
	}
	content, _ := os.ReadFile(worker)
	os.WriteFile(worker, []byte(strings.Replace(string(content), "Database test", "Renamed database", 1)), 0600)
	up("tools/worker")
	up("core/homepage")
	if checksum() == first {
		t.Fatal("changed catalog did not trigger config rollout")
	}
	second := checksum()
	settings := filepath.Join(home, "config", "settings.yaml")
	writeFile(t, settings, "title: Synthetic dashboard\n")
	up("core/homepage")
	if checksum() == second {
		t.Fatal("other selected config changes did not trigger rollout")
	}
}
