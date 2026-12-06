package labctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func catalogConsumerFixture(digest, cluster string) string {
	s := strings.ReplaceAll(generatedFixture, "tools-demo", "consumer-test")
	return strings.Replace(s, "  name: demo\n  namespace: consumer-test\nspec:\n  replicas:",
		"  name: demo\n  namespace: consumer-test\n  annotations:\n    konverter.homepage/catalog-source: \""+digest+"\"\n    konverter.homepage/catalog-cluster: "+cluster+"\nspec:\n  replicas:", 1)
}

func TestCatalogConsumerSourceChecks(t *testing.T) {
	for _, failure := range []string{"none", "missing", "missing-receipt", "record-alias", "receipt-alias", "uninstalling", "empty-uninstalling", "uid", "owner", "descriptor", "expressions", "digest", "cluster"} {
		t.Run(failure, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = catalogFixture()
			invokeKube(t, c, f, o, "up")
			data, _ := os.ReadFile(catalogPath(o))
			var record catalogRecord
			json.Unmarshal(data, &record)
			digest := publishedCatalogDigest(map[string]catalogRecord{fmt.Sprintf("%x.json", record.Stack): record})
			if failure == "missing-receipt" {
				os.Remove(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
			}
			if failure == "uninstalling" || failure == "empty-uninstalling" {
				path := filepath.Join(o.StateDir, "receipts", "tools", "demo.json")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var receipt stackReceipt
				if err := json.Unmarshal(data, &receipt); err != nil {
					t.Fatal(err)
				}
				receipt.Uninstalling = true
				data, err = json.Marshal(receipt)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "empty-uninstalling" {
				record.Entries = []catalogEntry{}
				data, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(catalogPath(o), data, 0600); err != nil {
					t.Fatal(err)
				}
				digest = publishedCatalogDigest(map[string]catalogRecord{})
			}
			if failure == "record-alias" || failure == "receipt-alias" {
				path := catalogPath(o)
				if failure == "receipt-alias" {
					path = filepath.Join(o.StateDir, "receipts", "tools", "demo.json")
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
			if failure == "none" || failure == "empty-uninstalling" {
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

func TestCatalogConsumerReadablePathValidation(t *testing.T) {
	for _, mode := range []string{"mismatch", "invalid-component", "catalog-symlink", "receipt-symlink", "receipt-file-symlink", "legacy-root-file"} {
		t.Run(mode, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = catalogFixture()
			invokeKube(t, c, f, o, "up")
			catalog := catalogPath(o)
			receipt := filepath.Join(o.StateDir, "receipts", "tools", "demo.json")
			data, err := os.ReadFile(catalog)
			if err != nil {
				t.Fatal(err)
			}
			var record catalogRecord
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			digest := publishedCatalogDigest(map[string]catalogRecord{fmt.Sprintf("%x.json", record.Stack): record})
			switch mode {
			case "mismatch":
				err = os.Rename(catalog, filepath.Join(filepath.Dir(catalog), "different.json"))
				if err == nil {
					var receiptData []byte
					receiptData, err = os.ReadFile(receipt)
					if err == nil {
						err = os.WriteFile(filepath.Join(filepath.Dir(receipt), "different.json"), receiptData, 0600)
					}
				}
			case "invalid-component":
				err = os.Rename(filepath.Dir(catalog), filepath.Join(o.StateDir, "catalog", "invalid!"))
			case "catalog-symlink":
				target := filepath.Join(o.StateDir, "valid-catalog.json")
				err = os.WriteFile(target, data, 0600)
				if err == nil {
					err = os.Remove(catalog)
				}
				if err == nil {
					err = os.Symlink(target, catalog)
				}
			case "receipt-symlink":
				producer := filepath.Join(o.StateDir, "receipts", "tools")
				saved := filepath.Join(o.StateDir, "saved-producer-receipts")
				err = os.Rename(producer, saved)
				if err == nil {
					err = os.Symlink(saved, producer)
				}
			case "receipt-file-symlink":
				var receiptData []byte
				receiptData, err = os.ReadFile(receipt)
				target := filepath.Join(o.StateDir, "valid-receipt.json")
				if err == nil {
					err = os.WriteFile(target, receiptData, 0600)
				}
				if err == nil {
					err = os.Remove(receipt)
				}
				if err == nil {
					err = os.Symlink(target, receipt)
				}
			case "legacy-root-file":
				err = os.WriteFile(filepath.Join(o.StateDir, "catalog", fmt.Sprintf("%x.json", record.Stack)), data, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.generated = catalogConsumerFixture(digest, "cluster-one")
			before := len(f.objects)
			err = c.KubernetesService(context.Background(), f, "up", "core/homepage", o)
			if err == nil {
				t.Fatal("invalid catalog accepted")
			}
			if (mode == "catalog-symlink" || mode == "receipt-file-symlink") && !errors.Is(err, syscall.ELOOP) {
				t.Fatalf("expected no-follow leaf error, got %v", err)
			}
			if mode == "receipt-symlink" && !errors.Is(err, syscall.ENOTDIR) {
				t.Fatalf("expected no-follow directory error, got %v", err)
			}
			if len(f.objects) != before {
				t.Fatal("invalid catalog caused consumer writes")
			}
		})
	}
}

func TestCatalogConsumerScanBound(t *testing.T) {
	for _, count := range []int{509, 510} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = catalogFixture()
			invokeKube(t, c, f, o, "up")
			data, err := os.ReadFile(catalogPath(o))
			if err != nil {
				t.Fatal(err)
			}
			var record catalogRecord
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			digest := publishedCatalogDigest(map[string]catalogRecord{fmt.Sprintf("%x.json", record.Stack): record})
			for i := 0; i < count; i++ {
				if err := os.WriteFile(filepath.Join(o.StateDir, "catalog", fmt.Sprintf(".tmp-%d", i)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.generated = catalogConsumerFixture(digest, "cluster-one")
			err = c.KubernetesService(context.Background(), f, "up", "core/homepage", o)
			if (err != nil) != (count == 510) {
				t.Fatalf("scan with %d temporary files: %v", count, err)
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
