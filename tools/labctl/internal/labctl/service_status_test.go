package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestKubernetesStatusDoesNotMutateOrConvert(t *testing.T) {
	c, f, target := kubeFixture(t)
	invokeKube(t, c, f, target, "up")
	receipt := filepath.Join(target.StateDir, "receipts", "tools", "demo.json")
	before, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	f.objects["v1/ConfigMap/tools-demo/settings"]["data"] = map[string]any{"secret": "synthetic-private-config"}
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	deployment.metadata()["generation"] = float64(2)
	deployment["status"] = map[string]any{"observedGeneration": 2, "replicas": 1, "updatedReplicas": 1, "readyReplicas": 1, "availableReplicas": 1, "terminatingReplicas": 0}
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, "version: 1\nbackend: kubernetes\nservices:\n - tools/demo:\n     state: down\n     converterConfig: missing.yaml\n     secrets: {TOKEN: {file: nonexistent}}\n")
	target.Konverter = ""
	var out bytes.Buffer
	c.Out, c.Err = &out, &out
	f.calls = nil
	if err := c.StatusConfig(context.Background(), f, config, "kubernetes", "tools/demo", target); err != nil {
		t.Fatal(err)
	}
	var status stackStatus
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.ConfiguredState != "down" || status.Ownership != "verified" || status.SubmittedIntent != "not-recorded" ||
		status.ApplicationHealth != "not-verified" || strings.Contains(out.String(), "synthetic-private") {
		t.Fatal("unsafe status", out.String())
	}
	found := false
	for _, resource := range status.Resources {
		if resource.Observation != nil {
			found = resource.Observation.State == "rollout-ready" && resource.Observation.SpecReplicas == 1
		}
	}
	if !found {
		t.Fatal("rollout observation missing")
	}
	for _, call := range f.calls {
		if call.executable != "kubectl" || !slices.Contains([]string{"config", "get"}, call.args[5]) {
			t.Fatalf("status performed a write or conversion: %v", call)
		}
	}
	after, err := os.ReadFile(receipt)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("status changed receipt")
	}
	entries, err := os.ReadDir(target.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".lock") || strings.HasPrefix(entry.Name(), ".target-") {
			t.Fatal("status left transient state")
		}
	}
}

func TestKubernetesStatusRejectsUnverifiedState(t *testing.T) {
	for _, condition := range []string{"missing", "replaced", "foreign", "uid-less", "wrong-cluster", "locked", "lost-receipt"} {
		t.Run(condition, func(t *testing.T) {
			c, f, target := kubeFixture(t)
			invokeKube(t, c, f, target, "up")
			target.Konverter = ""
			path := filepath.Join(target.StateDir, "receipts", "tools", "demo.json")
			object := f.objects["apps/v1/Deployment/tools-demo/demo"]
			switch condition {
			case "missing":
				delete(f.objects, reference(object).key())
			case "replaced":
				object.metadata()["uid"] = "replacement"
			case "foreign":
				object.metadata()["labels"].(map[string]any)[ownerLabel] = "foreign"
			case "uid-less":
				data, _ := os.ReadFile(path)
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
			case "wrong-cluster":
				f.cluster = "other-cluster"
			case "locked":
				writeFile(t, filepath.Join(target.StateDir, "746f6f6c732f64656d6f.json.lock"), "retain")
			case "lost-receipt":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(path)
			f.calls = nil
			var out bytes.Buffer
			c.Out, c.Err = &out, &out
			if err := c.KubernetesStatus(context.Background(), f, "tools/demo", target); err == nil {
				t.Fatal("unsafe status accepted")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("status modified recovery receipt")
			}
			for _, call := range f.calls {
				if call.executable != "kubectl" || !slices.Contains([]string{"get", "config"}, call.args[5]) {
					t.Fatal("failed status mutated resources")
				}
			}
			if condition == "locked" {
				data, _ := os.ReadFile(filepath.Join(target.StateDir, "746f6f6c732f64656d6f.json.lock"))
				if string(data) != "retain" {
					t.Fatal("existing lock discarded")
				}
			}
			if condition == "uid-less" && !strings.Contains(out.String(), "uid-not-recorded") {
				t.Fatal("missing creation UID was treated as verified")
			}
		})
	}
}

func TestKubernetesStatusDoesNotInitializeState(t *testing.T) {
	c, f, target := kubeFixture(t)
	target.Konverter = ""
	if err := c.KubernetesStatus(context.Background(), f, "tools/demo", target); err == nil || len(f.calls) != 0 {
		t.Fatal("status initialized or contacted a target without receipts")
	}
	if _, err := os.Stat(target.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status created state directory")
	}
}

func TestDeploymentObservationsAreNotApplicationHealth(t *testing.T) {
	for _, test := range []struct {
		spec, observed, replicas, updated, ready, available, generation, terminating int
		want                                                                         string
	}{
		{1, 2, 1, 1, 1, 1, 2, 0, "rollout-ready"},
		{1, 1, 1, 1, 1, 1, 2, 0, "progressing"},
		{1, 2, 2, 1, 1, 1, 2, 0, "progressing"},
		{1, 2, 1, 1, 0, 0, 2, 0, "progressing"},
		{0, 2, 0, 0, 0, 0, 2, 0, "scaled-to-zero"},
		{0, 2, 0, 0, 0, 0, 2, 1, "progressing"},
		{1, 0, 0, 0, 0, 0, 0, 0, "unknown"},
	} {
		object := kubeObject{
			"metadata": map[string]any{"generation": test.generation},
			"spec":     map[string]any{"replicas": test.spec},
			"status":   map[string]any{"observedGeneration": test.observed, "replicas": test.replicas, "updatedReplicas": test.updated, "readyReplicas": test.ready, "availableReplicas": test.available, "terminatingReplicas": test.terminating},
		}
		if got := observeDeployment(object).State; got != test.want {
			t.Fatalf("%+v: %s", test, got)
		}
	}
	for _, spec := range []int{0, 1} {
		object := kubeObject{
			"metadata": map[string]any{"generation": 2},
			"spec":     map[string]any{"replicas": spec},
			"status":   map[string]any{"observedGeneration": 2, "replicas": spec, "updatedReplicas": spec, "readyReplicas": spec, "availableReplicas": spec},
		}
		if got := observeDeployment(object).State; got != "unknown" {
			t.Fatalf("missing terminatingReplicas must be unknown: %s", got)
		}
	}
}

type statusDocker struct {
	invocations []Invocation
	response    string
	fail        bool
}

func (d *statusDocker) Run(_ context.Context, in Invocation) error {
	d.invocations = append(d.invocations, in)
	_, _ = io.WriteString(in.Stderr, "synthetic-private-diagnostic")
	if d.fail {
		return errors.New("synthetic-private-error")
	}
	_, err := io.WriteString(in.Stdout, d.response)
	return err
}

func TestComposeStatusDoesNotReadSecretsOrExposeRawOutput(t *testing.T) {
	for _, response := range []string{
		`[{"Name":"demo","Service":"app","State":"running","Health":"","ExitCode":0,"Command":"synthetic-private-command"}]`,
		"{\"Name\":\"demo\",\"Service\":\"app\",\"State\":\"running\",\"Health\":\"\",\"ExitCode\":0,\"Command\":\"synthetic-private-command\"}\n",
	} {
		root := t.TempDir()
		config := filepath.Join(root, "services.yaml")
		writeFile(t, config, "backend: compose\ndefaults:\n  secrets: {TOKEN: {file: synthetic-private-missing}}\nservices:\n  - tools/demo: {}\n")
		writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "name: demo\nservices: {app: {image: synthetic}}\n")
		docker := &statusDocker{response: response}
		var out bytes.Buffer
		c := New(root, "unused", docker, &out, &out)
		if err := c.StatusConfig(context.Background(), nil, config, "compose", "tools/demo", KubernetesOptions{}); err != nil {
			t.Fatal(err)
		}
		var status stackStatus
		if err := json.Unmarshal(out.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.ContainerCount == nil || *status.ContainerCount != 1 || status.Containers[0].Health != "not-reported" ||
			strings.Contains(out.String(), "synthetic-private") || status.Ownership != "not-tracked" {
			t.Fatal("unsafe status", out.String())
		}
		in := docker.invocations[0]
		if !slices.Contains(in.Args, "ps") || !slices.Contains(in.Args, "--all") ||
			in.Env["TOKEN"] != "labctl-status-placeholder" || len(docker.invocations) != 1 {
			t.Fatal("status performed unexpected Docker operations")
		}
		docker.fail = true
		out.Reset()
		if err := c.StatusConfig(context.Background(), nil, config, "compose", "tools/demo", KubernetesOptions{}); err == nil ||
			strings.Contains(err.Error()+out.String(), "synthetic-private") {
			t.Fatal("status error leaked diagnostics")
		}
	}
}

func TestComposeStatusRefusesSecretProjectIdentity(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "services.yaml")
	writeFile(t, config, "backend: compose\ndefaults:\n  secrets: {TOKEN: {file: missing}}\nservices:\n  - tools/demo: {}\n")
	writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "name: ${TOKEN}\nservices: {}\n")
	docker := &statusDocker{}
	c := New(root, "unused", docker, io.Discard, io.Discard)
	if err := c.StatusConfig(context.Background(), nil, config, "compose", "tools/demo", KubernetesOptions{}); err == nil || len(docker.invocations) != 0 {
		t.Fatal("secret-backed identity was guessed")
	}
}

func TestComposeStatusInterpolationVariableBoundaries(t *testing.T) {
	for _, test := range []struct {
		name   string
		reject bool
	}{
		{"${TOKENIZER}", false}, {"$TOKENIZER", false}, {"${TOKEN}", true},
		{"${TOKEN:-fallback}", true}, {"$TOKEN", true}, {"$$TOKEN", false},
		{"${OTHER:-${TOKEN}}", true},
	} {
		root := t.TempDir()
		config := filepath.Join(root, "services.yaml")
		writeFile(t, config, "backend: compose\ndefaults:\n  environment: {TOKENIZER: demo}\n  secrets: {TOKEN: {file: missing}}\nservices:\n  - tools/demo: {}\n")
		writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "name: '"+test.name+"'\nservices: {}\n")
		docker := &statusDocker{}
		c := New(root, "unused", docker, io.Discard, io.Discard)
		err := c.StatusConfig(context.Background(), nil, config, "compose", "tools/demo", KubernetesOptions{})
		if (err != nil) != test.reject {
			t.Fatalf("%s: %v", test.name, err)
		}
	}
}

func TestContainerStatusRejectsMalformedResponses(t *testing.T) {
	for _, response := range []string{
		`{"Command":"synthetic-private-value"}`,
		`[{"Name":"demo","State":"running"}]`,
		`null`,
		`{"Name":"demo","Service":"app","State":"running"} synthetic-private-value`,
	} {
		_, err := parseContainerStatus([]byte(response))
		if err == nil || strings.Contains(err.Error(), "synthetic-private") {
			t.Fatal("invalid provider response was accepted or exposed", err)
		}
	}
	for _, response := range []string{"", "[]", "\n  "} {
		containers, err := parseContainerStatus([]byte(response))
		if err != nil || len(containers) != 0 {
			t.Fatal("empty result should report zero containers")
		}
	}
}
