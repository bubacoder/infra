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

	"github.com/bubacoder/infra/tools/labctl/internal/konverter"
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

	options := PlanOptions{Stack: "tools/second", Mode: "down", Kubernetes: target}
	if err := c.PlanConfig(context.Background(), config, "kubernetes", options); err != nil {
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
	if err := c.PlanConfig(context.Background(), config, "kubernetes", options); err != nil {
		t.Fatal("down plan attempted conversion", err)
	}
	out.Reset()
	if err := c.PlanConfig(context.Background(), config, "kubernetes", PlanOptions{Kubernetes: target}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil || len(plan.Stacks) != 2 ||
		plan.Stacks[0].Stack != "tools/first" || plan.Stacks[1].Stack != "tools/second" {
		t.Fatal("manifest order lost")
	}
}

func TestPlanReportsSafeConversionErrorAndStack(t *testing.T) {
	c, _, target := kubeFixture(t)
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, "version: 1\nbackend: kubernetes\nservices:\n  - tools/demo: {}\n")
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), "services: {demo: {image: synthetic}}\n")
	var out, diagnostics bytes.Buffer
	c.Out, c.Err = &out, &diagnostics
	c.convert = func(context.Context, konverter.Options) (konverter.Result, error) {
		return konverter.Result{}, konverter.ErrRequiredStackProfileMissing
	}
	err := c.PlanConfig(context.Background(), config, "kubernetes", PlanOptions{Kubernetes: target, Convert: true})
	if err == nil || !strings.Contains(err.Error(), "tools/demo") ||
		!strings.Contains(err.Error(), "required stack profile") || strings.Contains(err.Error()+diagnostics.String(), "synthetic-private") {
		t.Fatalf("unsafe or unhelpful error: %v", err)
	}
}

func TestPlanReportsSecretConsumerErrorAndStack(t *testing.T) {
	c, _, target := kubeFixture(t)
	config := filepath.Join(c.Root, "profile", "services.yaml")
	writeFile(t, config, "version: 1\nbackend: kubernetes\nservices:\n  - tools/demo:\n      secrets: {MISSING_KEY: {file: synthetic-private-path}}\n")
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), "services: {demo: {environment: {OTHER: value}}}\n")
	err := c.PlanConfig(context.Background(), config, "kubernetes", PlanOptions{Kubernetes: target, Convert: true})
	if err == nil || !strings.Contains(err.Error(), "tools/demo") || !strings.Contains(err.Error(), "MISSING_KEY") ||
		strings.Contains(err.Error(), "synthetic-private-path") {
		t.Fatalf("unsafe or unhelpful error: %v", err)
	}
}

func TestPlanDiagnosticFilteringIsFailClosed(t *testing.T) {
	err := safePlanConversionError(errors.New("synthetic-private-error"))
	if !strings.Contains(err.Error(), "withheld") || strings.Contains(err.Error(), "synthetic-private") {
		t.Fatal(err)
	}
	if err := safePlanConversionError(conversionValidationError("invalid converter output")); !strings.Contains(err.Error(), "invalid converter output") {
		t.Fatal(err)
	}
}

func TestOfflineMigrationProfile(t *testing.T) {
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	c := New(root, "offline", nil, &out, &diagnostics)
	config := filepath.Join(root, "config-example/profiles/kubernetes/offline.yaml")
	if err := c.PlanConfig(context.Background(), config, "kubernetes", PlanOptions{Convert: true}); err != nil {
		t.Fatal(err)
	}
	var plan deploymentPlan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.LiveChecks || plan.SecretValuesRead || len(plan.Stacks) != 10 {
		t.Fatal("expected a complete offline preview")
	}
	for _, stack := range plan.Stacks {
		ns := strings.ReplaceAll(stack.Stack, "/", "-")
		grants, routes := 0, 0
		for _, resource := range stack.Resources {
			if resource.Kind == "Namespace" && resource.Name != ns || resource.Kind != "Namespace" && resource.Namespace != ns {
				t.Fatal("unexpected namespace", stack.Stack, resource)
			}
			if resource.Kind == "CiliumNetworkPolicy" && strings.HasPrefix(resource.Name, "allow-from-") {
				grants++
			}
			if resource.Kind == "IngressRoute" {
				routes++
			}
			if stack.Stack == "automation/esphome-device-builder" && resource.Kind == "Service" {
				t.Fatal("disconnected stack published a Service")
			}
		}
		wantGrants, wantRoutes := 0, 1
		switch stack.Stack {
		case "database/postgresql", "database/mongodb":
			wantGrants, wantRoutes = 1, 0
		case "automation/esphome-device-builder":
			wantRoutes = 0
		}
		if !stack.ResourcesEvaluated || len(stack.Resources) == 0 || grants != wantGrants || routes != wantRoutes {
			t.Fatal("unexpected migration resources", stack.Stack, grants, routes)
		}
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
	c.convert = func(ctx context.Context, options konverter.Options) (konverter.Result, error) {
		result, err := f.convert(ctx, options)
		result.Warnings = []string{"synthetic-private-warning"}
		return result, err
	}
	if err := c.PlanConfig(context.Background(), config, "kubernetes", options); err != nil {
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
	if !found || strings.Contains(out.String()+diagnostics.String(), "synthetic-private") || len(f.conversions) != 1 {
		t.Fatal("unsafe or incomplete conversion preview")
	}
	if len(f.conversions[0].Environment) != 0 || f.conversions[0].SecretEnvironment["app"]["TOKEN"].Name != "app-credentials" {
		t.Fatal("secret references were not passed safely")
	}
	out.Reset()
	f.convertErr = true
	err := c.PlanConfig(context.Background(), config, "kubernetes", options)
	f.convertErr = false
	if err == nil || strings.Contains(err.Error()+out.String()+diagnostics.String(), "synthetic-private") {
		t.Fatal("conversion failure leaked diagnostics")
	}
	f.generated = generatedFixture
	if err := c.PlanConfig(context.Background(), config, "kubernetes", options); err == nil ||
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
	if err := c.PlanConfig(context.Background(), config, "compose", PlanOptions{}); err != nil {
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
