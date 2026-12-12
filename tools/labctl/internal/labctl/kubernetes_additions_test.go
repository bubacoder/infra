package labctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const addedConfigMap = `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: relay-config
  namespace: tools-demo
data:
  config: synthetic
`

type configMapCollision struct {
	*fakeKubernetes
	injected bool
}

func TestStopRejectsLiveUIDLessDeployment(t *testing.T) {
	c, f, options := kubeFixture(t)
	invokeKube(t, c, f, options, "up")
	path := filepath.Join(options.StateDir, "receipts", "tools", "demo.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var receipt stackReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	for i := range receipt.Resources {
		if receipt.Resources[i].workload() {
			receipt.Resources[i].UID = ""
		}
	}
	data, _ = json.Marshal(receipt)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	before := len(f.calls)
	err = c.KubernetesService(context.Background(), f, "down", "tools/demo", options)
	if err == nil || !strings.Contains(err.Error(), "without a recorded UID") {
		t.Fatalf("ambiguous Deployment must not be stopped: %v", err)
	}
	for _, call := range f.calls[before:] {
		if call.executable == "kubectl" && len(call.args) > 5 && call.args[5] == "patch" {
			t.Fatal("down mutated a workload with an unverified identity")
		}
	}
}

func (c *configMapCollision) Run(ctx context.Context, executable string, in Invocation) error {
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] == "create" &&
		!c.injected && !slices.Contains(in.Args, "--dry-run=server") {
		i := slices.Index(in.Args, "-f")
		if i < 0 || in.Args[i+1] == "-" {
			return c.fakeKubernetes.Run(ctx, executable, in)
		}
		data, err := os.ReadFile(in.Args[i+1])
		if err != nil {
			return err
		}
		var object kubeObject
		if err := json.Unmarshal(data, &object); err != nil {
			return err
		}
		if reference(object).Name == "relay-config" {
			object.metadata()["uid"] = "foreign-uid"
			object.metadata()["resourceVersion"] = "foreign-version"
			c.objects[reference(object).key()] = object
			c.injected = true
		}
	}
	return c.fakeKubernetes.Run(ctx, executable, in)
}

func TestExistingStackCanAddResourceWithoutAdoption(t *testing.T) {
	t.Run("new resource", func(t *testing.T) {
		c, f, o := kubeFixture(t)
		invokeKube(t, c, f, o, "up")
		f.generated = generatedFixture + addedConfigMap
		invokeKube(t, c, f, o, "up")
		if f.objects["v1/ConfigMap/tools-demo/relay-config"] == nil {
			t.Fatal("added ConfigMap was not created")
		}
		invokeKube(t, c, f, o, "up")
	})
	t.Run("foreign collision", func(t *testing.T) {
		c, f, o := kubeFixture(t)
		invokeKube(t, c, f, o, "up")
		f.generated = generatedFixture + addedConfigMap
		key := "v1/ConfigMap/tools-demo/relay-config"
		f.objects[key] = kubeObject{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{
			"name": "relay-config", "namespace": "tools-demo", "uid": "foreign-uid",
		}}
		before := len(f.calls)
		if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil || !strings.Contains(err.Error(), "adoption") {
			t.Fatalf("foreign addition was not rejected: %v", err)
		}
		for _, call := range f.calls[before:] {
			if call.executable == "kubectl" && len(call.args) > 5 &&
				(call.args[5] == "create" || call.args[5] == "apply" || call.args[5] == "patch") {
				t.Fatal("collision caused a cluster mutation")
			}
		}
	})
	t.Run("collision after preflight", func(t *testing.T) {
		c, f, o := kubeFixture(t)
		invokeKube(t, c, f, o, "up")
		f.generated = generatedFixture + addedConfigMap
		commands := &configMapCollision{fakeKubernetes: f}
		if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil || !commands.injected {
			t.Fatal("concurrent collision was not rejected")
		}
		before := len(f.calls)
		err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o)
		if err == nil || !strings.Contains(err.Error(), "without a recorded UID") {
			t.Fatalf("retry accepted an ambiguous creation: %v", err)
		}
		for _, call := range f.calls[before:] {
			if call.executable == "kubectl" && len(call.args) > 5 &&
				(call.args[5] == "create" || call.args[5] == "apply" || call.args[5] == "patch") {
				t.Fatal("retry mutated resources")
			}
		}
	})
}
