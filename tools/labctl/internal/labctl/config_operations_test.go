package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestConfiguredDockerServiceSelectsOnlyRegisteredStack(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "profile", "services.yaml")
	writeFile(t, config, `backend: compose
defaults:
  environment: {SHARED: common}
services:
  - tools/demo:
      state: down
      environment: {SHARED: selected}
      secrets: {TOKEN: {file: token}}
  - tools/other:
      secrets: {OTHER: {file: missing-unrelated-secret}}
`)
	writeFile(t, filepath.Join(root, "profile", "token"), "synthetic-token\n")
	writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "services: {app: {image: synthetic}}\n")
	docker := &recordedDocker{}
	c := New(root, "not-selected", docker, io.Discard, io.Discard)
	if err := c.ServiceConfig(context.Background(), nil, "compose", config, "restart", "tools/demo", DockerOptions{}, KubernetesOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(docker.invocations) != 1 || docker.invocations[0].Env["SHARED"] != "selected" ||
		docker.invocations[0].Env["TOKEN"] != "synthetic-token" || slices.Contains(docker.invocations[0].Args, "other") {
		t.Fatal("wrong selected inputs", docker.invocations)
	}
	if _, err := os.Lstat(filepath.Join(root, "config", "profiles", "localhost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("selected service changed localhost link")
	}
	if err := c.ServiceConfig(context.Background(), nil, "compose", config, "restart", "tools/missing", DockerOptions{}, KubernetesOptions{}); err == nil {
		t.Fatal("unregistered stack accepted")
	}
	if len(docker.invocations) != 1 {
		t.Fatal("unregistered stack invoked Docker")
	}
	writeFile(t, config, "backend: compose\nservices:\n  - tools/demo: {}\n  - tools/other: {state: invalid}\n")
	if err := c.ServiceConfig(context.Background(), nil, "compose", config, "restart", "tools/demo", DockerOptions{}, KubernetesOptions{}); err == nil ||
		len(docker.invocations) != 1 {
		t.Fatal("invalid unrelated manifest structure was accepted")
	}
}

func TestSelectedDockerStackIgnoresUnrelatedExpansionCycle(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "services.yaml")
	writeFile(t, config, "backend: compose\nservices:\n  - tools/demo: {}\n  - tools/other:\n      environment: {LEFT: '${RIGHT}', RIGHT: '${LEFT}'}\n")
	writeFile(t, filepath.Join(root, "docker", "tools", "demo", "demo.yaml"), "services: {app: {image: synthetic}}\n")
	docker := &recordedDocker{}
	c := New(root, "host", docker, io.Discard, io.Discard)
	if err := c.ServiceConfig(context.Background(), nil, "compose", config, "restart", "tools/demo", DockerOptions{}, KubernetesOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(docker.invocations) != 1 {
		t.Fatal("selected operation was not invoked")
	}
	if err := ValidateDockerConfig(config); err == nil {
		t.Fatal("whole-manifest validation did not reject unrelated cycle")
	}
	if _, err := inspectionEntries(config, "compose", "tools/demo", KubernetesOptions{}); err != nil {
		t.Fatal("selected status/plan was blocked by unrelated expansion", err)
	}
	if _, err := inspectionEntries(config, "compose", "", KubernetesOptions{}); err == nil {
		t.Fatal("whole-manifest plan did not reject unrelated cycle")
	}
}

func TestConfiguredOperationsRejectEmptyStackBeforeInputs(t *testing.T) {
	c, _, target := kubeFixture(t)
	for _, backend := range []string{"compose", "kubernetes"} {
		if err := c.ServiceConfig(context.Background(), nil, backend, "not-read", "up", "", DockerOptions{}, target); err == nil ||
			!strings.Contains(err.Error(), "category/name") {
			t.Fatal("empty service selector accepted", err)
		}
		if err := c.StatusConfig(context.Background(), nil, "not-read", backend, "", target); err == nil ||
			!strings.Contains(err.Error(), "category/name") {
			t.Fatal("empty status selector accepted", err)
		}
	}
}

func TestConfiguredKubernetesServiceSelectsOnlyOneStack(t *testing.T) {
	c, commands, options, config := batchFixture(t)
	writeFile(t, config, `version: 1
backend: kubernetes
defaults:
  converterConfig: common.yaml
services:
  - tools/first:
      state: down
  - tools/second:
      converterConfig: missing-unrelated-converter.yaml
      secrets: {TOKEN: {file: missing-unrelated-secret}}
`)
	if err := c.ServiceConfig(context.Background(), commands, "kubernetes", config, "up", "tools/first", DockerOptions{}, options); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands.order, []string{"first"}) {
		t.Fatalf("operated on other stacks: %v", commands.order)
	}
	before := len(commands.fake.calls)
	if err := c.ServiceConfig(context.Background(), commands, "kubernetes", config, "up", "tools/missing", DockerOptions{}, options); err == nil || len(commands.fake.calls) != before {
		t.Fatal("unregistered service caused cluster calls")
	}
	options.Konverter = ""
	if err := os.Remove(filepath.Join(filepath.Dir(config), "common.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := c.ServiceConfig(context.Background(), commands, "kubernetes", config, "down", "tools/first", DockerOptions{}, options); err != nil {
		t.Fatal(err)
	}
	if len(commands.order) != 1 {
		t.Fatal("down converted")
	}
}

func TestConfigPlanOfflineSelectionAndPrivacy(t *testing.T) {
	c, _, target, config := batchFixture(t)
	var out bytes.Buffer
	c.Out = &out
	writeFile(t, config, `version: 1
backend: kubernetes
defaults:
  converterConfig: missing-platform.yaml
  loggingPolicy: cluster
  environment: {PUBLIC: synthetic-private-value}
  secrets: {TOKEN: {file: synthetic-private-path}}
services:
  - tools/first: {state: down}
  - tools/second: {}
`)
	target.StateDir = filepath.Join(c.Root, "not-created")
	target.Konverter = ""
	options := PlanOptions{Stack: "tools/second", Mode: "down", Kubernetes: target}
	if err := c.PlanConfig(context.Background(), nil, config, "kubernetes", options); err != nil {
		t.Fatal(err)
	}
	var plan deploymentPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.LiveChecks || plan.SecretValuesRead || len(plan.Stacks) != 1 || plan.Stacks[0].Stack != "tools/second" ||
		plan.Stacks[0].ConfiguredState != "up" || plan.Stacks[0].Operation != "down" || plan.Stacks[0].ResourcesEvaluated {
		t.Fatalf("wrong plan: %s", &out)
	}
	if strings.Contains(out.String(), "synthetic-private") {
		t.Fatal("plan exposed input value/path")
	}
	if _, err := os.Stat(target.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plan initialized state")
	}
	out.Reset()
	options.Convert = true
	if err := c.PlanConfig(context.Background(), nil, config, "kubernetes", options); err != nil {
		t.Fatal("down plan attempted conversion", err)
	}
	out.Reset()
	if err := c.PlanConfig(context.Background(), nil, config, "kubernetes", PlanOptions{Kubernetes: target}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || len(plan.Stacks) != 2 ||
		plan.Stacks[0].Stack != "tools/first" || plan.Stacks[1].Stack != "tools/second" {
		t.Fatal("manifest order lost")
	}
}

type privateConversion struct {
	fake       *fakeKubernetes
	fail       bool
	diagnostic string
}

func (p privateConversion) Run(ctx context.Context, executable string, in Invocation) error {
	p.fake.t.Helper()
	if executable != "converter" {
		p.fake.t.Fatal("offline plan contacted cluster")
	}
	_, _ = io.WriteString(in.Stdout, "synthetic-private-diagnostic")
	_, _ = io.WriteString(in.Stderr, "synthetic-private-diagnostic")
	_, _ = io.WriteString(in.Stderr, p.diagnostic)
	if p.fail {
		return errors.New("synthetic-private-error")
	}
	return p.fake.Run(ctx, executable, in)
}

func TestPlanReportsSafeConversionErrorAndStack(t *testing.T) {
	c, f, target := kubeFixture(t)
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, "version: 1\nbackend: kubernetes\nservices:\n  - tools/demo: {}\n")
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), "services: {demo: {image: synthetic}}\n")
	var out, diagnostics bytes.Buffer
	c.Out, c.Err = &out, &diagnostics
	err := c.PlanConfig(context.Background(), privateConversion{fake: f, fail: true, diagnostic: "\nError: openat kubernetes.yaml: no such file or directory\n"}, config, "kubernetes", PlanOptions{Kubernetes: target, Convert: true})
	if err == nil || !strings.Contains(err.Error(), "tools/demo") ||
		!strings.Contains(err.Error(), "kubernetes.yaml") || strings.Contains(err.Error()+diagnostics.String(), "synthetic-private") {
		t.Fatalf("unsafe or unhelpful error: %v", err)
	}
}

func TestPlanReportsSecretConsumerErrorAndStack(t *testing.T) {
	c, _, target := kubeFixture(t)
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, "version: 1\nbackend: kubernetes\nservices:\n  - tools/demo:\n      secrets: {MISSING_KEY: {file: synthetic-private-path}}\n")
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), "services: {demo: {environment: {OTHER: value}}}\n")
	err := c.PlanConfig(context.Background(), nil, config, "kubernetes", PlanOptions{Kubernetes: target, Convert: true})
	if err == nil || !strings.Contains(err.Error(), "tools/demo") || !strings.Contains(err.Error(), "MISSING_KEY") ||
		strings.Contains(err.Error(), "synthetic-private-path") {
		t.Fatalf("unsafe or unhelpful error: %v", err)
	}
}

func TestPlanDiagnosticFilteringIsBoundedAndFailClosed(t *testing.T) {
	var diagnostic cappedDiagnostic
	input := strings.Repeat("x", 80*1024) + "\nError: openat kubernetes.yaml: no such file or directory\n"
	if n, err := diagnostic.Write([]byte(input)); err != nil || n != len(input) || diagnostic.Len() != 64*1024 {
		t.Fatal("converter diagnostics were not capped")
	}
	var copied cappedDiagnostic
	if _, err := io.Copy(&copied, io.LimitReader(strings.NewReader(input), int64(len(input)))); err != nil || copied.Len() != 64*1024 {
		t.Fatal("copied converter diagnostics were not capped")
	}
	if _, err := io.WriteString(&copied, input); err != nil || copied.Len() != 64*1024 {
		t.Fatal("string converter diagnostics were not capped")
	}
	for _, text := range []string{
		"Error: openat synthetic-private.yaml: no such file or directory",
		"Error: openat kubernetes.yaml: no such file or directory synthetic-private-value",
		strings.Repeat("x", 80*1024),
	} {
		err := safePlanConversionError(errors.New("synthetic-private-error"), text)
		if !strings.Contains(err.Error(), "withheld") || strings.Contains(err.Error(), "synthetic-private") {
			t.Fatalf("unsafe diagnostic: %v", err)
		}
	}
	if err := safePlanConversionError(errors.New("invalid converter output"), ""); !strings.Contains(err.Error(), "invalid converter output") {
		t.Fatal("safe labctl validation error was withheld")
	}
}

func TestConfigPlanConversionUsesSecretReferencesOnly(t *testing.T) {
	c, f, target := kubeFixture(t)
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    spec:
      containers:
        - name: app
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-credentials, key: TOKEN}
`, 1)
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, `version: 1
backend: kubernetes
services:
  - tools/demo:
      secrets: {TOKEN: {file: synthetic-private-missing-secret}}
`)
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), "services:\n  app:\n    environment: {TOKEN: '${TOKEN}'}\n")
	var out, diagnostics bytes.Buffer
	c.Out, c.Err = &out, &diagnostics
	options := PlanOptions{Kubernetes: target, Convert: true}
	if err := c.PlanConfig(context.Background(), privateConversion{fake: f}, config, "kubernetes", options); err != nil {
		t.Fatal(err)
	}
	var plan deploymentPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	resources := plan.Stacks[0].Resources
	if !plan.Stacks[0].ResourcesEvaluated || len(resources) != 6 {
		t.Fatal("generated resource identities absent", resources)
	}
	found := false
	for _, resource := range resources {
		if resource.Kind == "Secret" && resource.Name == "app-credentials" && resource.Namespace == "tools-demo" {
			found = true
		}
	}
	if !found || strings.Contains(out.String()+diagnostics.String(), "synthetic-private") || len(f.calls) != 1 {
		t.Fatal("unsafe or incomplete conversion preview")
	}
	args := f.calls[0].args
	if slices.Contains(args, "--env") {
		t.Fatal("secret value passed to converter")
	}
	outputPath := args[slices.Index(args, "--output")+1]
	if _, err := os.Stat(filepath.Dir(outputPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("conversion workspace retained")
	}
	out.Reset()
	err := c.PlanConfig(context.Background(), privateConversion{fake: f, fail: true}, config, "kubernetes", options)
	if err == nil || strings.Contains(err.Error()+out.String()+diagnostics.String(), "synthetic-private") {
		t.Fatal("conversion failure leaked diagnostics")
	}
	f.generated = generatedFixture
	if err := c.PlanConfig(context.Background(), privateConversion{fake: f}, config, "kubernetes", options); err == nil ||
		!strings.Contains(err.Error(), "not referenced") {
		t.Fatal("preview silently proposed an unused managed Secret")
	}
}

func TestComposePlanShowsOverridesWithoutDockerOrSecrets(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "services.yaml")
	writeFile(t, config, `backend: compose
defaults:
  environment: {GPU_COMPOSE_SUFFIX: gpu, PUBLIC: synthetic-private-value}
  secrets: {TOKEN: {file: synthetic-private-missing}}
services:
  - ai/demo: {}
`)
	base := filepath.Join(root, "docker", "ai", "demo", "demo.yaml")
	override := filepath.Join(root, "docker", "ai", "demo", "demo-gpu.yaml")
	writeFile(t, base, "services: {app: {image: synthetic}}\n")
	writeFile(t, override, "services: {app: {devices: ['/synthetic-device']}}\n")
	var out bytes.Buffer
	c := New(root, "unused", nil, &out, io.Discard)
	if err := c.PlanConfig(context.Background(), nil, config, "compose", PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	var plan deploymentPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Stacks[0].ComposeFiles, []string{base, override}) ||
		!reflect.DeepEqual(plan.Stacks[0].SourceServices, []string{"app"}) || strings.Contains(out.String(), "synthetic-private") {
		t.Fatal("wrong Compose plan", out.String())
	}
}
