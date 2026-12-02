package labctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const catalogDescriptor = `{"version":1,"group":"Storage","name":"Database test","namespace":"tools-demo","podSelector":"app.kubernetes.io/instance=demo,app.kubernetes.io/name=tools-demo","icon":"mongodb.png"}`

func catalogFixture() string {
	s := strings.Replace(generatedFixture, "  name: demo\n  namespace: tools-demo\nspec:\n  replicas:", "  name: demo\n  namespace: tools-demo\n  annotations:\n    konverter.homepage/catalog-entry: '"+catalogDescriptor+"'\nspec:\n  replicas:", 1)
	return strings.Replace(s, "  replicas: 1\n", `  replicas: 1
  selector:
    matchLabels:
      app.kubernetes.io/name: tools-demo
      app.kubernetes.io/instance: demo
  template:
    metadata:
      labels:
        app.kubernetes.io/name: tools-demo
        app.kubernetes.io/instance: demo
`, 1)
}

func catalogPath(o KubernetesOptions) string {
	return filepath.Join(o.StateDir, "catalog", "746f6f6c732f64656d6f.json")
}

func TestCatalogPublicationLifecycle(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = catalogFixture()
	f.afterCreate = func(object kubeObject) {
		if _, err := os.Stat(catalogPath(o)); !os.IsNotExist(err) {
			t.Fatal("catalog published before apply finished")
		}
	}
	invokeKube(t, c, f, o, "up")
	data, err := os.ReadFile(catalogPath(o))
	if err != nil {
		t.Fatal(err)
	}
	var record catalogRecord
	if json.Unmarshal(data, &record) != nil || record.Version != 1 || record.Cluster != "cluster-one" || record.Stack != "tools/demo" || record.Owner == "" || len(record.Entries) != 1 {
		t.Fatal("invalid receipt-bound catalog")
	}
	entry := record.Entries[0]
	if entry.Workload.UID == "" || entry.Workload.Name != "demo" || entry.Card.Name != "Database test" {
		t.Fatal("catalog not bound to workload UID")
	}
	info, _ := os.Stat(catalogPath(o))
	if info.Mode().Perm() != 0600 {
		t.Fatal("catalog not private")
	}
	before := string(data)
	invokeKube(t, c, f, o, "down")
	data, _ = os.ReadFile(catalogPath(o))
	if string(data) != before {
		t.Fatal("down removed/changed catalog")
	}
	invokeKube(t, c, f, o, "up")
	data, _ = os.ReadFile(catalogPath(o))
	if string(data) != before {
		t.Fatal("repeated up changed stable record")
	}
	// Removing producer metadata retires stale entries only after successful up.
	f.generated = generatedFixture
	invokeKube(t, c, f, o, "up")
	data, _ = os.ReadFile(catalogPath(o))
	json.Unmarshal(data, &record)
	if len(record.Entries) != 0 {
		t.Fatal("stale entry not retired")
	}
}

func TestCatalogFailuresPreservePublishedRecord(t *testing.T) {
	for _, failure := range []string{"preflight", "apply", "ownership", "foreign-record"} {
		t.Run(failure, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = catalogFixture()
			invokeKube(t, c, f, o, "up")
			before, _ := os.ReadFile(catalogPath(o))
			switch failure {
			case "preflight":
				f.failDryRun = true
			case "apply":
				f.failCreate = "Deployment"
			case "ownership":
				for _, obj := range f.objects {
					if reference(obj).workload() {
						obj.metadata()["uid"] = "foreign"
					}
				}
			case "foreign-record":
				var d map[string]any
				json.Unmarshal(before, &d)
				d["owner"] = "foreign"
				before, _ = json.Marshal(d)
				os.WriteFile(catalogPath(o), before, 0600)
			}
			if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
				t.Fatal("injected failure accepted")
			}
			after, _ := os.ReadFile(catalogPath(o))
			if string(after) != string(before) {
				t.Fatal("failure changed published record")
			}
		})
	}
}

func TestCatalogBoundary(t *testing.T) {
	for _, replacement := range []string{
		strings.Replace(catalogDescriptor, `"version":1`, `"version":2`, 1),
		strings.Replace(catalogDescriptor, `"group":"Storage"`, `"group":""`, 1),
		strings.Replace(catalogDescriptor, `"namespace":"tools-demo"`, `"namespace":"foreign"`, 1),
		strings.Replace(catalogDescriptor, `"icon":"mongodb.png"`, `"widget":{"key":"synthetic-secret"}`, 1),
		strings.Replace(catalogDescriptor, `"icon":"mongodb.png"`, `"icon":"https://user:synthetic-secret@example.invalid/icon.png"`, 1),
		strings.Replace(catalogDescriptor, `app.kubernetes.io/instance=demo,app.kubernetes.io/name=tools-demo`, `app.kubernetes.io/name=tools-demo`, 1),
		catalogDescriptor + `{}`,
		strings.Replace(catalogDescriptor, `"version":1`, `"version":1,"version":1`, 1),
	} {
		c, f, o := kubeFixture(t)
		f.generated = strings.Replace(catalogFixture(), catalogDescriptor, replacement, 1)
		if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
			t.Fatal("invalid descriptor accepted")
		}
		if len(f.objects) != 0 {
			t.Fatal("invalid descriptor caused cluster writes")
		}
	}
}

func TestStrictCatalogJSONExactFieldNames(t *testing.T) {
	record := `{"version":1,"stack":"s","clusterUID":"c","owner":"o","entries":[{"workload":{"apiVersion":"apps/v1","kind":"Deployment","name":"demo","namespace":"tools-demo"},"card":` + catalogDescriptor + `}]}`
	receipt := `{"version":1,"stack":"s","clusterUID":"c","owner":"o","resources":[{"apiVersion":"apps/v1","kind":"Deployment","name":"demo"}]}`
	for _, tc := range []struct {
		name, data string
		output     any
		valid      bool
	}{
		{"valid card", catalogDescriptor, &catalogCard{}, true},
		{"valid record", record, &catalogRecord{}, true},
		{"valid receipt", receipt, &stackReceipt{}, true},
		{"card alias", strings.Replace(catalogDescriptor, `"version"`, `"Version"`, 1), &catalogCard{}, false},
		{"alias then canonical", strings.Replace(catalogDescriptor, `"version":1`, `"Version":2,"version":1`, 1), &catalogCard{}, false},
		{"canonical then alias", strings.Replace(catalogDescriptor, `"version":1`, `"version":1,"Version":2`, 1), &catalogCard{}, false},
		{"duplicate", strings.Replace(catalogDescriptor, `"version":1`, `"version":1,"version":1`, 1), &catalogCard{}, false},
		{"record alias", strings.Replace(record, `"clusterUID"`, `"clusterUid"`, 1), &catalogRecord{}, false},
		{"entry alias", strings.Replace(record, `"workload"`, `"Workload"`, 1), &catalogRecord{}, false},
		{"nested workload alias", strings.Replace(record, `"apiVersion"`, `"ApiVersion"`, 1), &catalogRecord{}, false},
		{"nested card alias", strings.Replace(record, `"podSelector"`, `"PodSelector"`, 1), &catalogRecord{}, false},
		{"nested receipt alias", strings.Replace(receipt, `"apiVersion"`, `"ApiVersion"`, 1), &stackReceipt{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := strictCatalogJSON([]byte(tc.data), tc.output)
			if (err == nil) != tc.valid {
				t.Fatalf("strictCatalogJSON() = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestCatalogSelectorExpressions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		valid bool
	}{
		{"empty", []any{}, true},
		{"restrictive", []any{map[string]any{"key": "other", "operator": "Exists"}}, false},
		{"null", nil, false},
		{"invalid", "not a list", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := catalogCard{}
			if err := json.Unmarshal([]byte(catalogDescriptor), &card); err != nil {
				t.Fatal(err)
			}
			workload := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Name: "demo", Namespace: "tools-demo"}
			object := kubeObject{"spec": map[string]any{"selector": map[string]any{
				"matchLabels":      map[string]any{"app.kubernetes.io/instance": "demo", "app.kubernetes.io/name": "tools-demo"},
				"matchExpressions": tc.value,
			}}}
			if err := card.validate(workload, object); (err == nil) != tc.valid {
				t.Fatalf("validate() = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestCatalogSelectorExpressionsPreflight(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = strings.Replace(catalogFixture(), "    matchLabels:\n", "    matchExpressions:\n      - key: extra\n        operator: Exists\n    matchLabels:\n", 1)
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("selector with matchExpressions accepted")
	}
	if len(f.objects) != 0 {
		t.Fatal("invalid selector caused cluster writes")
	}
}

func TestCatalogFinalVerificationAndRecovery(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = catalogFixture()
	f.afterCreate = func(object kubeObject) {
		if reference(object).workload() {
			object.metadata()["annotations"].(map[string]any)[catalogAnnotation] = "{}"
		}
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("changed live descriptor published")
	}
	if _, err := os.Stat(catalogPath(o)); !os.IsNotExist(err) {
		t.Fatal("failed final verification published a record")
	}
	// The retained receipt safely recovers the same objects on retry.
	f.afterCreate = nil
	invokeKube(t, c, f, o, "up")
	if _, err := os.Stat(catalogPath(o)); err != nil {
		t.Fatal(err)
	}
}

func TestKubernetesRealKonverterCatalog(t *testing.T) {
	binary := realKonverterBinary(t)
	c, f, o := kubeFixture(t)
	compose := filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml")
	writeFile(t, compose, `name: demo
services:
  demo:
    image: example.invalid/worker:1
    restart: always
    labels:
      homepage.group: Storage
      homepage.name: Database test
      homepage.icon: mongodb.png
`)
	config := filepath.Join(c.Root, "converter.yaml")
	writeFile(t, config, "version: 1\nnamespace: tools-demo\nhomepageDiscovery: true\n")
	o.ConverterConfigs = []string{config}
	commands := &realConversion{fake: f, binary: binary}
	for _, operation := range []string{"up", "down", "up"} {
		if err := c.KubernetesService(context.Background(), commands, operation, "tools/demo", o); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(catalogPath(o))
	if err != nil {
		t.Fatal(err)
	}
	var record catalogRecord
	if json.Unmarshal(data, &record) != nil || len(record.Entries) != 1 || record.Entries[0].Workload.UID == "" {
		t.Fatal("real descriptor not published")
	}
}

func TestCatalogDirectorySymlinkRejected(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = catalogFixture()
	os.MkdirAll(o.StateDir, 0700)
	if err := os.Symlink(t.TempDir(), filepath.Join(o.StateDir, "catalog")); err != nil {
		t.Fatal(err)
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("symlink catalog accepted")
	}
	if len(f.objects) != 0 {
		t.Fatal("unsafe catalog caused cluster writes")
	}
}
