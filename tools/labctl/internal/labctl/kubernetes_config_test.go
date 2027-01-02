package labctl

import (
	"bytes"
	"context"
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

type batchCommands struct {
	fake        *fakeKubernetes
	order       []string
	conversions []konverter.Options
	failStack   string
	target      string
	targets     []string
	snapshots   []string
}

func (b *batchCommands) Run(ctx context.Context, executable string, in Invocation) error {
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] == "config" && in.Args[1] != "explicit-config" {
		data, err := os.ReadFile(in.Args[1])
		if err != nil {
			return err
		}
		b.snapshots = append(b.snapshots, in.Args[1])
		_, err = in.Stdout.Write(data)
		return err
	}
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] == "config" && b.target != "" {
		_, err := io.WriteString(in.Stdout, `{"clusters":[{"name":"pinned","target":"`+b.target+`"}],"contexts":[{"name":"explicit-context"}]}`)
		return err
	}
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] != "config" && b.target != "" {
		data, err := os.ReadFile(in.Args[1])
		if err != nil {
			return err
		}
		if slices.Contains([]string{"create", "apply", "patch", "delete"}, in.Args[5]) {
			b.targets = append(b.targets, string(data))
		}
	}
	return b.fake.Run(ctx, executable, in)
}

func (b *batchCommands) convert(ctx context.Context, options konverter.Options) (konverter.Result, error) {
	name := strings.TrimSuffix(filepath.Base(options.ComposeFile), ".yaml")
	b.order = append(b.order, name)
	b.conversions = append(b.conversions, options)
	if b.target != "" {
		b.target = "second-cluster"
	}
	if name == b.failStack {
		return konverter.Result{}, errors.New("synthetic conversion failure")
	}
	b.fake.generated = strings.ReplaceAll(generatedFixture, "tools-demo", "batch-"+name)
	return b.fake.convert(ctx, options)
}

func batchFixture(t *testing.T) (*Controller, *batchCommands, KubernetesOptions, string) {
	t.Helper()
	c, f, o := kubeFixture(t)
	for _, name := range []string{"first", "second", "third"} {
		writeFile(t, filepath.Join(c.DockerStacks, "tools", name, name+".yaml"), "services: {}\n")
	}
	dir := filepath.Join(c.Root, "batch")
	writeFile(t, filepath.Join(dir, "common.yaml"), "version: 1\n")
	writeFile(t, filepath.Join(dir, "second.yaml"), "version: 1\n")
	writeFile(t, filepath.Join(dir, "env", ".env"), "TIMEZONE=UTC\n")
	config := filepath.Join(dir, "services.yaml")
	writeFile(t, config, `version: 1
defaults:
  converterConfig: common.yaml
  clusterEnvPath: env
  dependencyPolicy: app-retry
  environment:
    TIMEZONE: UTC
    SHARED: common
services:
  - tools/first: {}
  - tools/second:
      state: up
      converterConfig: second.yaml
      dependencyPolicy: reject
      environment:
        TIMEZONE: Europe/Budapest
  - tools/third: {}
`)
	commands := &batchCommands{fake: f}
	c.convert = commands.convert
	return c, commands, o, config
}

func TestKubernetesConfigOrderDefaultsAndOverrides(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands.order, []string{"first", "second", "third"}) {
		t.Fatal(commands.order)
	}
	dir := filepath.Dir(config)
	for i, options := range commands.conversions {
		configFiles := []string{filepath.Join(dir, "common.yaml")}
		policy, zone := "app-retry", "TIMEZONE=UTC"
		if i == 1 {
			configFiles = append(configFiles, filepath.Join(dir, "second.yaml"))
			policy, zone = "reject", "TIMEZONE=Europe/Budapest"
		}
		if !slices.Equal(options.ConfigFiles, configFiles) ||
			options.ClusterEnvPath != filepath.Join(dir, "env") ||
			options.DependencyPolicy != policy ||
			!slices.Equal(options.Environment, []string{"SHARED=common", zone}) {
			t.Fatalf("unexpected merged conversion settings: %+v", options)
		}
	}
	// Down needs receipts, not conversion inputs.
	if err := os.Remove(filepath.Join(dir, "common.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "second.yaml")); err != nil {
		t.Fatal(err)
	}
	before := len(commands.conversions)
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "down", o); err != nil {
		t.Fatal(err)
	}
	if len(commands.conversions) != before {
		t.Fatal("down invoked converter")
	}
	for _, obj := range commands.fake.objects {
		if reference(obj).workload() && obj["spec"].(map[string]any)["replicas"] != float64(0) {
			t.Fatal("workload not stopped")
		}
	}
}

func TestKubernetesProfileEnvironmentReferences(t *testing.T) {
	c, _, target, config := batchFixture(t)
	writeFile(t, config, `version: 1
defaults:
  environment:
    ROOT: /default
    MEDIA: ${ROOT}/media
    BOOKS: ${MEDIA}/books
services:
  - tools/first:
      environment:
        ROOT: /override
`)
	entries, err := c.loadKubernetesConfigSelection(config, "", target, "tools/first")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(entries[0].options.Environment, "BOOKS=/override/media/books") {
		t.Fatalf("nested environment not expanded: %v", entries[0].options.Environment)
	}
	inspected, err := inspectionEntries(config, "kubernetes", "tools/first", target)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inspected[0].kubernetes.Environment, "BOOKS=/override/media/books") {
		t.Fatalf("inspection did not use expanded environment: %v", inspected[0].kubernetes.Environment)
	}
}

func TestKubernetesProfileEnvironmentRejectsUnsafeReferences(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		secrets map[string]secretFileReference
		helper  map[string]secretFileReference
	}{
		{"missing", map[string]string{"PATH": "${MISSING}"}, nil, nil},
		{"cycle", map[string]string{"A": "${B}", "B": "${A}"}, nil, nil},
		{"secret", map[string]string{"PATH": "${TOKEN}"}, map[string]secretFileReference{"TOKEN": {File: "unused"}}, nil},
		{"shadowed secret", map[string]string{"TOKEN": "public", "PATH": "${TOKEN}"}, map[string]secretFileReference{"TOKEN": {File: "unused"}}, nil},
		{"helper secret", map[string]string{"PATH": "${TOKEN}"}, nil, map[string]secretFileReference{"TOKEN": {File: "unused"}}},
		{"default expression", map[string]string{"PATH": "${ROOT:-/tmp}"}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := kubernetesSettings{Environment: tt.env, Secrets: tt.secrets, HelperSecrets: tt.helper}
			var options KubernetesOptions
			if err := expandKubernetesEnvironment(&options, settings, kubernetesSettings{}); err == nil {
				t.Fatal("expected invalid environment reference to fail")
			}
		})
	}
}

func TestSecretReferencesPreflightBeforeBatch(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "second", "second.yaml"), "services:\n  worker:\n    environment: {token: '${OTHER}'}\n")
	writeFile(t, config, `version: 1
services:
  - tools/first: {}
  - tools/second:
      secrets:
        token: {file: missing-private-file}
`)
	err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o)
	if err == nil || strings.Contains(err.Error(), "missing-private-file") {
		t.Fatalf("expected redacted secret preflight failure: %v", err)
	}
	if len(commands.order) != 0 || len(commands.fake.objects) != 0 {
		t.Fatal("batch started before secret preflight")
	}
}

func TestAmbiguousSecretStopsEntireBatch(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "second", "second.yaml"),
		"services:\n  app:\n    environment: {TOKEN: x}\n  worker:\n    environment: {TOKEN: y}\n")
	writeFile(t, config, "version: 1\nservices:\n - tools/first: {}\n - tools/second:\n     secrets:\n       TOKEN: {file: unused}\n")
	err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o)
	if err == nil || !strings.Contains(err.Error(), "exactly one") || len(commands.fake.calls) != 0 {
		t.Fatalf("ambiguous secret did not stop batch: %v", err)
	}
}

func TestKubernetesConfigRejectsWholeFileBeforeCommands(t *testing.T) {
	for name, content := range map[string]string{
		"version":                   "version: 2\nservices: []\n",
		"missing-version":           "services: []\n",
		"unknown":                   "version: 1\nservices: []\ncontext: implicit\n",
		"duplicate-key":             "version: 1\nversion: 1\nservices: []\n",
		"multi-document":            "version: 1\nservices: []\n---\nversion: 1\n",
		"empty":                     "version: 1\nservices: []\n",
		"duplicate-stack":           "version: 1\nservices:\n - tools/first: {}\n - tools/first: {}\n",
		"later-invalid-state":       "version: 1\nservices:\n - tools/first: {}\n - tools/second:\n     state: recreate\n",
		"multi-key-entry":           "version: 1\nservices:\n - tools/first: {}\n   core/second: {}\n",
		"legacy-format":             "version: 1\nservices:\n - tools:\n   - name: first\n",
		"traversal":                 "version: 1\nservices:\n - tools/../first: {}\n",
		"unknown-settings":          "version: 1\nservices:\n - tools/first:\n     context: foreign\n",
		"legacy-kubernetes-wrapper": "version: 1\nservices:\n - tools/first:\n     kubernetes: {}\n",
		"legacy-converter-configs":  "version: 1\ndefaults:\n converterConfigs: [common.yaml]\nservices:\n - tools/first: {}\n",
		"converter-config-list":     "version: 1\ndefaults:\n converterConfig: [common.yaml]\nservices:\n - tools/first: {}\n",
		"bad-policy":                "version: 1\nservices:\n - tools/first: {}\n - tools/second:\n     loggingPolicy: allow\n",
		"missing-later-input":       "version: 1\nservices:\n - tools/first: {}\n - tools/second:\n     converterConfig: missing.yaml\n",
		"bad-environment-key":       "version: 1\nservices:\n - tools/first:\n     environment:\n       INVALID=KEY: synthetic\n",
		"duplicate-environment-key": "version: 1\nservices:\n - tools/first:\n     environment:\n       TIMEZONE: UTC\n       TIMEZONE: Europe/Budapest\n",
		"duplicate-config-path":     "version: 1\ndefaults:\n converterConfig: common.yaml\nservices:\n - tools/first:\n     converterConfig: ./common.yaml\n",
	} {
		t.Run(name, func(t *testing.T) {
			c, commands, o, config := batchFixture(t)
			writeFile(t, config, content)
			if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err == nil {
				t.Fatal("invalid config accepted")
			}
			if len(commands.fake.calls) != 0 {
				t.Fatal("invalid batch contacted tools or cluster")
			}
		})
	}
}

func TestKubernetesConfigMissingReceiptStopsDownWithoutConversion(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	err := c.ApplyKubernetesConfig(context.Background(), commands, config, "down", o)
	if err == nil || !strings.Contains(err.Error(), "cannot load stack receipt") {
		t.Fatal(err)
	}
	if len(commands.conversions) > 0 || len(commands.fake.objects) > 0 {
		t.Fatal("down converted or created resources")
	}
}

func TestKubernetesConfigMixedStatesAndNoPruning(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
		t.Fatal(err)
	}
	third := map[string]string{}
	for key, obj := range commands.fake.objects {
		if reference(obj).Namespace == "batch-third" || (reference(obj).Kind == "Namespace" && reference(obj).Name == "batch-third") {
			third[key] = text(obj.metadata(), "uid")
		}
	}
	if len(third) == 0 {
		t.Fatal("third stack has no resources")
	}
	writeFile(t, config, `version: 1
services:
  - tools/first:
      state: down
  - tools/second:
`)
	commands.order = nil
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands.order, []string{"second"}) {
		t.Fatal("down invoked conversion", commands.order)
	}
	for key, uid := range third {
		obj, ok := commands.fake.objects[key]
		if !ok || text(obj.metadata(), "uid") != uid {
			t.Fatalf("omitted stack resource %s was removed or replaced", key)
		}
	}
	for _, obj := range commands.fake.objects {
		r := reference(obj)
		if !r.workload() {
			continue
		}
		replicas, _ := desiredReplicas(obj)
		want := 1
		if r.Namespace == "batch-first" {
			want = 0
		}
		if replicas != want {
			t.Fatalf("%s replicas %d, want %d", r.Namespace, replicas, want)
		}
	}
}

func TestKubernetesBatchPinsTargetAcrossDispatches(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	commands.target = "first-cluster"
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
		t.Fatal(err)
	}
	if len(commands.targets) == 0 || len(commands.snapshots) != 3 {
		t.Fatalf("missing dispatches or writes: %d %d", len(commands.snapshots), len(commands.targets))
	}
	for _, target := range commands.targets {
		if !strings.Contains(target, `"target":"first-cluster"`) || strings.Contains(target, "second-cluster") {
			t.Fatal("write targeted a different cluster")
		}
	}
	for _, snapshot := range commands.snapshots {
		if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("batch target snapshot not removed: %v", err)
		}
	}
}

type cancelAfterFirst struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelAfterFirst) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Started tools/first ")) {
		w.cancel()
	}
	return w.Buffer.Write(p)
}

func TestKubernetesBatchCancellationBeforeDispatch(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Out = &cancelAfterFirst{cancel: cancel}
	err := c.ApplyKubernetesConfig(ctx, commands, config, "", o)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "not started: tools/second, tools/third") ||
		strings.Contains(err.Error(), "partially applied") {
		t.Fatalf("incorrect cancellation report: %v", err)
	}
	if !reflect.DeepEqual(commands.order, []string{"first"}) {
		t.Fatalf("unexpected dispatches: %v", commands.order)
	}
	for _, snapshot := range commands.snapshots {
		if _, statErr := os.Stat(snapshot); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("batch target snapshot not removed after cancellation: %v", statErr)
		}
	}
}

func TestKubernetesBatchExpandsHomeInputs(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeFile(t, filepath.Join(home, "converter.yaml"), "version: 1\n")
	if err := os.Mkdir(filepath.Join(home, "overlay"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, config, "version: 1\ndefaults:\n  converterConfig: ~/converter.yaml\n  clusterEnvPath: '~'\n  envOverlayPath: ~/overlay\nservices:\n  - tools/first: {}\n")
	if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
		t.Fatal(err)
	}
	options := commands.conversions[0]
	if !slices.Equal(options.ConfigFiles, []string{filepath.Join(home, "converter.yaml")}) ||
		options.ClusterEnvPath != home || options.EnvOverlayPath != filepath.Join(home, "overlay") {
		t.Fatalf("unexpected expanded paths: %+v", options)
	}
}

func TestKubernetesConfigRealConverter(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	for _, name := range []string{"first", "second"} {
		writeFile(t, filepath.Join(c.DockerStacks, "tools", name, name+".yaml"), "name: "+name+"\nservices:\n  worker:\n    image: example.invalid/worker:1\n    restart: always\n")
		writeFile(t, filepath.Join(filepath.Dir(config), name+".yaml"), "version: 1\nnamespace: batch-"+name+"\n")
	}
	writeFile(t, config, `version: 1
defaults:
  converterConfig: common.yaml
services:
  - tools/first:
      converterConfig: first.yaml
  - tools/second:
      converterConfig: second.yaml
`)
	c.convert = nil
	for _, mode := range []string{"", "down", "up"} {
		if err := c.ApplyKubernetesConfig(context.Background(), commands, config, mode, o); err != nil {
			t.Fatal(err)
		}
	}
	workloads := map[string]bool{}
	for _, obj := range commands.fake.objects {
		if r := reference(obj); r.workload() {
			replicas, err := desiredReplicas(obj)
			if err != nil || replicas != 1 {
				t.Fatal("up did not restore replicas")
			}
			workloads[r.Namespace] = true
		}
	}
	if !reflect.DeepEqual(workloads, map[string]bool{"batch-first": true, "batch-second": true}) {
		t.Fatal("per-stack namespace inputs lost", workloads)
	}
}

func TestDestinationOwnedDatabaseIngress(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	c.convert = nil
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "first", "first.yaml"), `name: postgresql
services:
  postgresql:
    image: example.invalid/postgres:18
    restart: always
    expose: ["5432"]
    networks: [proxy]
networks:
  proxy: {external: true}
`)
	writeFile(t, config, "version: 1\nservices:\n  - tools/first:\n      converterConfig: db.yaml\n")
	apply := func(callers string) kubeObject {
		t.Helper()
		writeFile(t, filepath.Join(filepath.Dir(config), "db.yaml"), "version: 1\nnamespace: database-postgresql\nnetworkPolicy: cilium\ningressFrom:\n  database-postgresql/postgresql: "+callers+"\n")
		if err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o); err != nil {
			t.Fatal(err)
		}
		var found kubeObject
		for _, obj := range commands.fake.objects {
			r := reference(obj)
			if r.Namespace != "" && r.Namespace != "database-postgresql" {
				t.Fatal("foreign namespace write", r)
			}
			if r.Kind == "CiliumNetworkPolicy" && strings.HasPrefix(r.Name, "allow-from-") {
				if found != nil {
					t.Fatal("multiple policies for the same destination")
				}
				found = obj
			}
		}
		if found == nil {
			t.Fatal("missing destination policy")
		}
		return found
	}
	policy := apply(`{"tools-mattermost/mattermost": "5432/tcp"}`)
	spec := policy["spec"].(map[string]any)
	want := map[string]any{
		"endpointSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "database-postgresql", "app.kubernetes.io/instance": "postgresql"}},
		"description":      "Destination-owned cross-namespace ingress",
		"ingress": []any{map[string]any{
			"fromEndpoints": []any{map[string]any{"matchLabels": map[string]any{"k8s:io.kubernetes.pod.namespace": "tools-mattermost", "k8s:app.kubernetes.io/name": "tools-mattermost", "k8s:app.kubernetes.io/instance": "mattermost"}}},
			"toPorts":       []any{map[string]any{"ports": []any{map[string]any{"port": "5432", "protocol": "TCP"}}}},
		}},
	}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("incorrect ingress scope: %#v", spec)
	}
	revoked := apply("{}")
	if reference(revoked).Name != reference(policy).Name || !reflect.DeepEqual(revoked["spec"].(map[string]any)["ingress"], []any{map[string]any{}}) {
		t.Fatal("revocation must replace the same policy with Cilium default-deny ingress")
	}
}

func TestKubernetesConfigStopsAndReportsPartialProgress(t *testing.T) {
	c, commands, o, config := batchFixture(t)
	commands.failStack = "second"
	err := c.ApplyKubernetesConfig(context.Background(), commands, config, "", o)
	if err == nil {
		t.Fatal("failed batch succeeded")
	}
	for _, want := range []string{"tools/second", "completed: tools/first", "not started: tools/third", "synthetic conversion failure"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q: %s", want, err)
		}
	}
	if !reflect.DeepEqual(commands.order, []string{"first", "second"}) {
		t.Fatal(commands.order)
	}
	for _, obj := range commands.fake.objects {
		if reference(obj).Namespace == "batch-third" {
			t.Fatal("continued past failure")
		}
	}
}
