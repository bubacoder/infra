package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

type configuredTargetCommands struct {
	delegate   Commands
	kubeconfig string
}

func (c configuredTargetCommands) Run(ctx context.Context, executable string, in Invocation) error {
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] == "config" && in.Args[1] == c.kubeconfig {
		args := append([]string(nil), in.Args...)
		args[1] = "explicit-config"
		in.Args = args
	}
	return c.delegate.Run(ctx, executable, in)
}

func TestConfiguredKubernetesTarget(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "services.yaml")
	k := &kubernetesTarget{Kubeconfig: "client.yaml", Context: "k3s", StateDir: "state"}
	got, err := resolveConfiguredTarget(filename, k, KubernetesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kubeconfig != filepath.Join(dir, "client.yaml") || got.Context != "k3s" || got.StateDir != filepath.Join(dir, "state") {
		t.Fatalf("unexpected target: %+v", got)
	}
	if _, err := resolveConfiguredTarget(filename, k, got); err != nil {
		t.Fatalf("matching flags rejected: %v", err)
	}
	for _, conflict := range []KubernetesOptions{
		{Kubeconfig: filepath.Join(dir, "other")},
		{Context: "other"},
		{StateDir: filepath.Join(dir, "other")},
	} {
		if _, err := resolveConfiguredTarget(filename, k, conflict); err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("conflicting target accepted: %+v", conflict)
		}
	}
}

func TestPlanUsesConfiguredKubernetesTarget(t *testing.T) {
	c, _, target, config := batchFixture(t)
	writeFile(t, config, `version: 1
backend: kubernetes
kubernetes:
  kubeconfig: client.yaml
  context: k3s
  stateDir: state
services:
  - tools/first: {}
`)
	var out bytes.Buffer
	c.Out = &out
	if err := c.PlanConfig(context.Background(), nil, config, "kubernetes", PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	var plan deploymentPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Target.Context != "k3s" || plan.Target.Kubeconfig != filepath.Join(filepath.Dir(config), "client.yaml") ||
		plan.Target.StateDir != filepath.Join(filepath.Dir(config), "state") {
		t.Fatalf("unexpected target: %+v", plan.Target)
	}
	if err := c.PlanConfig(context.Background(), nil, config, "kubernetes", PlanOptions{Kubernetes: target}); err == nil {
		t.Fatal("conflicting flags were accepted")
	}
}

func TestKubernetesTargetRequiresAllFields(t *testing.T) {
	_, _, _, config := batchFixture(t)
	writeFile(t, config, "version: 1\nbackend: kubernetes\nkubernetes: {context: k3s}\nservices:\n  - tools/first: {}\n")
	if err := ValidateKubernetesConfig(config); err == nil {
		t.Fatal("incomplete target accepted")
	}
}

func TestApplyUsesConfiguredKubernetesTarget(t *testing.T) {
	c, commands, target, config := batchFixture(t)
	writeFile(t, config, `version: 1
backend: kubernetes
kubernetes:
  kubeconfig: client.yaml
  context: explicit-context
  stateDir: state
services:
  - tools/first: {}
`)
	resolved := filepath.Join(filepath.Dir(config), "client.yaml")
	target.Kubeconfig, target.Context, target.StateDir = "", "", ""
	runner := configuredTargetCommands{delegate: commands, kubeconfig: resolved}
	if err := c.ApplyKubernetesConfig(context.Background(), runner, config, "", target); err != nil {
		t.Fatal(err)
	}
}
