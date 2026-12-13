package labctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const generatedFixture = `apiVersion: v1
kind: Namespace
metadata:
  name: tools-demo
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: data
  namespace: tools-demo
spec:
  accessModes: [ReadWriteOnce]
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
  namespace: tools-demo
data:
  public: synthetic
---
apiVersion: v1
kind: Service
metadata:
  name: demo
  namespace: tools-demo
spec:
  ports: [{port: 80}]
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: tools-demo
spec:
  replicas: 1
`

type commandCall struct {
	executable string
	args       []string
	object     kubeObject
}

type fakeKubernetes struct {
	t             *testing.T
	calls         []commandCall
	objects       map[string]kubeObject
	generated     string
	cluster       string
	failDryRun    bool
	failCreate    string
	convertErr    bool
	version       int
	failOwnership bool
	applyReplicas []any
	afterCreate   func(kubeObject)
	afterPatch    func(kubeObject, string)
	failSecretGet bool
	failKindGet   string
}

func (f *fakeKubernetes) Run(_ context.Context, executable string, in Invocation) error {
	f.t.Helper()
	call := commandCall{executable: executable, args: slices.Clone(in.Args)}
	if executable == "converter" {
		f.calls = append(f.calls, call)
		if f.convertErr {
			return errors.New("conversion rejected")
		}
		i := slices.Index(in.Args, "--output")
		return os.WriteFile(in.Args[i+1], []byte(f.generated), 0600)
	}
	if executable != "kubectl" {
		f.t.Fatalf("unexpected executable: %s", executable)
	}
	if len(in.Args) < 6 || in.Args[0] != "--kubeconfig" ||
		in.Args[2] != "--context" || in.Args[3] != "explicit-context" ||
		in.Args[4] != "--request-timeout=30s" {
		f.t.Fatalf("implicit target: %v", in.Args)
	}
	args := in.Args[5:]
	if args[0] == "config" {
		if in.Args[1] != "explicit-config" || !slices.Contains(args, "--raw") || !slices.Contains(args, "--flatten") {
			f.t.Fatal("target resolution must use the original explicit config")
		}
		f.calls = append(f.calls, call)
		_, err := io.WriteString(in.Stdout, `{"clusters":[{"name":"pinned"}],"contexts":[{"name":"explicit-context"}]}`)
		return err
	}
	if !strings.HasPrefix(filepath.Base(in.Args[1]), ".target-") {
		f.t.Fatal("call did not use private target snapshot")
	}
	if data, err := os.ReadFile(in.Args[1]); err != nil || !strings.Contains(string(data), `"pinned"`) {
		f.t.Fatal("target snapshot missing")
	}
	if info, err := os.Stat(in.Args[1]); err != nil || info.Mode().Perm() != 0600 {
		f.t.Fatal("target snapshot is not private")
	}
	dry := slices.Contains(args, "--dry-run=server")
	if args[0] == "create" || args[0] == "apply" {
		i := slices.Index(args, "-f")
		var data []byte
		var err error
		if args[i+1] == "-" {
			data, err = io.ReadAll(in.Stdin)
		} else {
			data, err = os.ReadFile(args[i+1])
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &call.object); err != nil {
			return err
		}
	}
	f.calls = append(f.calls, call)
	if args[0] == "get" && slices.Contains(args, "jsonpath={.metadata.uid}") {
		_, err := io.WriteString(in.Stdout, f.cluster)
		return err
	}
	switch args[0] {
	case "get":
		if f.failKindGet != "" && strings.EqualFold(args[1], f.failKindGet) {
			f.failKindGet = ""
			return errors.New("injected post-create GET failure")
		}
		if f.failSecretGet && args[1] == "Secret" {
			f.failSecretGet = false
			return errors.New("injected Secret GET failure")
		}
		namespace := ""
		if i := slices.Index(args, "--namespace"); i >= 0 {
			namespace = args[i+1]
		}
		for _, object := range f.objects {
			r := reference(object)
			if strings.EqualFold(r.resource(), args[1]) && r.Name == args[2] && r.Namespace == namespace {
				// kubectl hides managedFields unless explicitly requested, even
				// with JSON output. Keep fake ownership checks faithful to it.
				if !slices.Contains(args, "--show-managed-fields") {
					data, err := json.Marshal(object)
					if err != nil {
						return err
					}
					var visible kubeObject
					if err := json.Unmarshal(data, &visible); err != nil {
						return err
					}
					delete(visible.metadata(), "managedFields")
					return json.NewEncoder(in.Stdout).Encode(visible)
				}
				return json.NewEncoder(in.Stdout).Encode(object)
			}
		}
		return nil
	case "create", "apply":
		r := reference(call.object)
		existing := f.objects[r.key()]
		if args[0] == "create" && existing != nil {
			return errors.New("already exists")
		}
		if existing != nil && r.workload() {
			spec, _ := call.object["spec"].(map[string]any)
			strategy, _ := spec["strategy"].(map[string]any)
			oldSpec, _ := existing["spec"].(map[string]any)
			oldStrategy, _ := oldSpec["strategy"].(map[string]any)
			if text(strategy, "type") == "Recreate" && oldStrategy["rollingUpdate"] != nil {
				return errors.New("rollingUpdate forbidden for Recreate")
			}
		}
		if dry {
			if f.failDryRun && r.Kind == "Deployment" {
				return errors.New("preflight rejected")
			}
			return nil
		}
		if f.failCreate == r.Kind {
			return errors.New("injected write failure")
		}
		f.version++
		uid := fmt.Sprintf("uid-%d", f.version)
		if existing != nil {
			uid = text(existing.metadata(), "uid")
			if text(call.object.metadata(), "uid") != uid ||
				text(call.object.metadata(), "resourceVersion") != text(existing.metadata(), "resourceVersion") {
				return errors.New("identity/version precondition missing")
			}
			if r.workload() {
				spec := call.object["spec"].(map[string]any)
				if _, exists := spec["replicas"]; exists {
					return errors.New("apply must not own scaled replicas")
				}
				replicas := existing["spec"].(map[string]any)["replicas"]
				for _, raw := range existing.metadata()["managedFields"].([]any) {
					entry := raw.(map[string]any)
					if text(entry, "manager") == "labctl" {
						fields := entry["fieldsV1"].(map[string]any)
						if owned, ok := fields["f:spec"].(map[string]any); ok {
							if _, owns := owned["f:replicas"]; owns {
								replicas = float64(1) // SSA omission defaults an exclusively owned field.
							}
						}
					}
				}
				spec["replicas"] = replicas
				f.applyReplicas = append(f.applyReplicas, replicas)
			}
			call.object.metadata()["managedFields"] = existing.metadata()["managedFields"]
		} else {
			fields := map[string]any{}
			if r.workload() {
				fields["f:spec"] = map[string]any{"f:replicas": map[string]any{}}
			}
			call.object.metadata()["managedFields"] = []any{map[string]any{
				"manager": "labctl-create", "operation": "Update", "apiVersion": r.APIVersion, "fieldsType": "FieldsV1", "fieldsV1": fields,
			}}
		}
		call.object.metadata()["uid"] = uid
		call.object.metadata()["resourceVersion"] = fmt.Sprint(f.version)
		f.objects[r.key()] = call.object
		err := json.NewEncoder(in.Stdout).Encode(call.object)
		if args[0] == "create" && f.afterCreate != nil {
			f.afterCreate(call.object)
		}
		return err
	case "patch":
		namespace := ""
		if i := slices.Index(args, "--namespace"); i >= 0 {
			namespace = args[i+1]
		}
		i := slices.Index(args, "-p")
		var patch []map[string]any
		if err := json.Unmarshal([]byte(args[i+1]), &patch); err != nil {
			return err
		}
		for _, object := range f.objects {
			r := reference(object)
			if r.resource() == args[1] && r.Name == args[2] && r.Namespace == namespace {
				if len(patch) != 3 || patch[0]["op"] != "test" || patch[0]["path"] != "/metadata/uid" ||
					patch[1]["op"] != "test" || patch[1]["path"] != "/metadata/resourceVersion" ||
					patch[2]["op"] != "replace" || patch[0]["value"] != text(object.metadata(), "uid") ||
					patch[1]["value"] != text(object.metadata(), "resourceVersion") ||
					(patch[2]["path"] != "/spec/replicas" && patch[2]["path"] != "/spec/strategy" && patch[2]["path"] != "/metadata/managedFields") {
					return errors.New("unguarded scale")
				}
				if dry {
					return nil
				}
				if patch[2]["path"] == "/metadata/managedFields" {
					if f.failOwnership {
						return errors.New("ownership precondition failed")
					}
					object.metadata()["managedFields"] = patch[2]["value"]
				} else if patch[2]["path"] == "/spec/strategy" {
					object["spec"].(map[string]any)["strategy"] = patch[2]["value"]
				} else {
					object["spec"].(map[string]any)["replicas"] = patch[2]["value"]
				}
				f.version++
				object.metadata()["resourceVersion"] = fmt.Sprint(f.version)
				if slices.Contains(args, "-o=json") {
					err := json.NewEncoder(in.Stdout).Encode(object)
					if f.afterPatch != nil {
						f.afterPatch(object, patch[2]["path"].(string))
					}
					return err
				}
				return nil
			}
		}
		return errors.New("workload missing")
	}
	return fmt.Errorf("unexpected kubectl command: %v", args)
}

func TestCreateUIDSurvivesFollowupGetFailure(t *testing.T) {
	c, f, options := kubeFixture(t)
	f.afterCreate = func(object kubeObject) {
		if reference(object).Kind == "Service" {
			f.afterCreate = nil
			f.failKindGet = "Service"
		}
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", options); err == nil {
		t.Fatal("expected post-create GET failure")
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", options); err != nil {
		t.Fatalf("retry failed after confirmed create: %v", err)
	}
}

func kubeFixture(t *testing.T) (*Controller, *fakeKubernetes, KubernetesOptions) {
	t.Helper()
	root := t.TempDir()
	c := New(root, "irrelevant-host", nil, io.Discard, io.Discard)
	f := &fakeKubernetes{t: t, objects: map[string]kubeObject{}, generated: generatedFixture, cluster: "cluster-one"}
	o := KubernetesOptions{Kubeconfig: "explicit-config", Context: "explicit-context",
		StateDir: filepath.Join(root, "state"), Konverter: "converter"}
	return c, f, o
}

func invokeKube(t *testing.T, c *Controller, f *fakeKubernetes, o KubernetesOptions, operation string) {
	t.Helper()
	if err := c.KubernetesService(context.Background(), f, operation, "tools/demo", o); err != nil {
		t.Fatal(err)
	}
}

func TestKubernetesUpDownUp(t *testing.T) {
	c, f, o := kubeFixture(t)
	o.ConverterConfigs = []string{"platform.yaml", "stack.yaml"}
	o.ClusterEnvPath, o.EnvOverlayPath = "cluster-env", "overlay"
	o.Environment = []string{"EXPLICIT=synthetic"}
	o.LoggingPolicy, o.DependencyPolicy = "cluster", "app-retry"
	invokeKube(t, c, f, o, "up")
	first := f.calls[2]
	want := []string{"--compose", filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml")}
	if first.executable != "converter" || !slices.Equal(first.args[:2], want) {
		t.Fatalf("wrong conversion: %+v", first)
	}
	for _, value := range []string{"platform.yaml", "stack.yaml", "cluster-env", "overlay", "EXPLICIT=synthetic", "cluster", "app-retry"} {
		if !slices.Contains(first.args, value) {
			t.Fatalf("missing explicit input %s", value)
		}
	}
	output := first.args[slices.Index(first.args, "--output")+1]
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private conversion artifacts were not cleaned")
	}
	if len(f.objects) != 5 {
		t.Fatalf("created %d resources", len(f.objects))
	}
	lastCreatedKind := ""
	for _, call := range f.calls {
		if call.executable == "kubectl" && call.args[5] == "create" {
			if slices.Contains(call.args, "--save-config") ||
				!slices.Contains(call.args, "--field-manager=labctl-create") {
				t.Fatal("creation must use explicit ownership without last-applied migration")
			}
			if !slices.Contains(call.args, "--dry-run=server") {
				lastCreatedKind = reference(call.object).Kind
			}
		}
	}
	if lastCreatedKind != "Deployment" {
		t.Fatal("workloads started before supporting resources")
	}
	for _, object := range f.objects {
		if text(object.metadata(), "uid") == "" {
			t.Fatal("unrecorded identity")
		}
	}
	receipts, _ := filepath.Glob(filepath.Join(o.StateDir, "receipts", "tools", "*.json"))
	if len(receipts) != 1 {
		t.Fatalf("receipts = %v", receipts)
	}
	data, _ := os.ReadFile(receipts[0])
	if strings.Contains(string(data), "synthetic") {
		t.Fatal("receipt contains configuration values")
	}
	beforeDown := len(f.calls)
	// Stop uses the receipt, not Compose inputs or even a converter executable.
	o.Konverter = ""
	invokeKube(t, c, f, o, "down")
	for _, call := range f.calls[beforeDown:] {
		if call.executable != "kubectl" || slices.Contains(call.args, "delete") ||
			slices.Contains(call.args, "apply") || slices.Contains(call.args, "create") {
			t.Fatalf("unexpected stop mutation: %+v", call)
		}
	}
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	if deployment["spec"].(map[string]any)["replicas"] != float64(0) {
		t.Fatal("down did not scale to zero")
	}
	beforeUp := len(f.calls)
	o.Konverter = "converter"
	f.generated = strings.ReplaceAll(f.generated, "replicas: 1", "replicas: 3")
	f.generated = strings.ReplaceAll(f.generated, "public: synthetic", "public: updated")
	invokeKube(t, c, f, o, "up")
	if f.objects["apps/v1/Deployment/tools-demo/demo"]["spec"].(map[string]any)["replicas"] != float64(3) {
		t.Fatal("up did not restore declared replicas")
	}
	if f.objects["v1/ConfigMap/tools-demo/settings"]["data"].(map[string]any)["public"] != "updated" {
		t.Fatal("up did not apply configuration changes")
	}
	for _, call := range f.calls[beforeUp:] {
		if call.object != nil && reference(call.object).retained() {
			t.Fatal("up updated retained namespace/storage")
		}
		if (slices.Contains(call.args, "--force-conflicts") && !slices.Contains(call.args, "--dry-run=server")) || slices.Contains(call.args, "--prune") {
			t.Fatal("unsafe apply flag")
		}
		if slices.Contains(call.args, "apply") &&
			(!slices.Contains(call.args, "--server-side") || !slices.Contains(call.args, "--field-manager=labctl")) {
			t.Fatal("update must avoid implicit kubectl migration")
		}
	}
}

func TestEmbeddedLoggingSelection(t *testing.T) {
	enabled, disabled := true, false
	defaults := kubernetesSettings{EmbeddedApplicationLogging: &enabled}
	if !resolveKubernetesSettings(".", defaults, kubernetesSettings{}, KubernetesOptions{}).EmbeddedApplicationLogging {
		t.Fatal("default selection was not retained")
	}
	if resolveKubernetesSettings(".", defaults, kubernetesSettings{EmbeddedApplicationLogging: &disabled}, KubernetesOptions{}).EmbeddedApplicationLogging {
		t.Fatal("stack cannot explicitly disable the default")
	}
	c, f, options := kubeFixture(t)
	options.EmbeddedApplicationLogging = true
	invokeKube(t, c, f, options, "up")
	found := false
	for _, call := range f.calls {
		if call.executable == "converter" && slices.Contains(call.args, "--embedded-application-logging") {
			found = true
		}
	}
	if !found {
		t.Fatal("explicit embedded logging was not passed to converter")
	}
}

func TestKubernetesRecreateTransition(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	deployment["spec"].(map[string]any)["strategy"] = map[string]any{
		"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": "25%", "maxUnavailable": "25%"},
	}
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", "  replicas: 1\n  strategy:\n    type: Recreate\n", 1)
	invokeKube(t, c, f, o, "up")
	current := f.objects["apps/v1/Deployment/tools-demo/demo"]
	strategy := current["spec"].(map[string]any)["strategy"].(map[string]any)
	if text(strategy, "type") != "Recreate" || strategy["rollingUpdate"] != nil {
		t.Fatal("strategy transition did not remove rollingUpdate")
	}
	dry, writes := 0, 0
	for _, call := range f.calls {
		if call.executable == "kubectl" && slices.Contains(call.args, "/spec/strategy") {
			t.Fatal("JSON patch is a single argument, not an unguarded path")
		}
		for _, arg := range call.args {
			if strings.Contains(arg, `"/spec/strategy"`) {
				if !strings.Contains(arg, `"/metadata/uid"`) || !strings.Contains(arg, `"/metadata/resourceVersion"`) {
					t.Fatal("strategy patch lacks UID/RV preconditions")
				}
				if slices.Contains(call.args, "--dry-run=server") {
					dry++
				} else {
					writes++
				}
			}
		}
	}
	if dry != 1 || writes != 1 {
		t.Fatalf("strategy patch counts: dry=%d writes=%d", dry, writes)
	}
	invokeKube(t, c, f, o, "up")
}

func TestRecreateTransitionRejectsReplacementAfterPatch(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	deployment["spec"].(map[string]any)["strategy"] = map[string]any{
		"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": "25%"},
	}
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", "  replicas: 1\n  strategy:\n    type: Recreate\n", 1)
	f.afterPatch = func(object kubeObject, path string) {
		if path == "/spec/strategy" {
			object.metadata()["uid"] = "replacement"
			object.metadata()["resourceVersion"] = "replacement-version"
		}
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("accepted replacement after strategy patch")
	}
	receipt, err := os.ReadFile(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
	if err != nil || strings.Contains(string(receipt), "replacement") {
		t.Fatal("replacement identity recorded in receipt")
	}
}

func TestFakeRejectsUnguardedPatch(t *testing.T) {
	_, f, _ := kubeFixture(t)
	target := filepath.Join(t.TempDir(), ".target-test")
	if err := os.WriteFile(target, []byte(`{"name":"pinned"}`), 0600); err != nil {
		t.Fatal(err)
	}
	object := kubeObject{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{
		"name": "demo", "namespace": "tools-demo", "uid": "uid", "resourceVersion": "1",
	}, "spec": map[string]any{"strategy": map[string]any{"type": "RollingUpdate"}}}
	f.objects[reference(object).key()] = object
	for _, invalid := range []string{
		`[{"op":"replace","path":"/metadata/uid","value":"uid"},{"op":"test","path":"/metadata/resourceVersion","value":"1"},{"op":"replace","path":"/spec/strategy","value":{"type":"Recreate"}}]`,
		`[{"op":"test","path":"/metadata/name","value":"uid"},{"op":"test","path":"/metadata/resourceVersion","value":"1"},{"op":"replace","path":"/spec/strategy","value":{"type":"Recreate"}}]`,
	} {
		args := []string{"--kubeconfig", target, "--context", "explicit-context", "--request-timeout=30s",
			"patch", "Deployment.apps", "demo", "--namespace", "tools-demo", "-p", invalid}
		if err := f.Run(context.Background(), "kubectl", Invocation{Args: args, Stdout: io.Discard}); err == nil {
			t.Fatal("fake accepted unguarded patch")
		}
	}
}

func TestRecreateTransitionRejectsForeignStrategyOwner(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	deployment["spec"].(map[string]any)["strategy"] = map[string]any{
		"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": "25%"},
	}
	fields := deployment.metadata()["managedFields"].([]any)
	deployment.metadata()["managedFields"] = append(fields, map[string]any{
		"manager": "foreign-controller", "apiVersion": "apps/v1",
		"fieldsV1": map[string]any{"f:spec": map[string]any{"f:strategy": map[string]any{}}},
	})
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", "  replicas: 1\n  strategy:\n    type: Recreate\n", 1)
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if err == nil || !strings.Contains(err.Error(), "foreign field owner") {
		t.Fatalf("foreign strategy owner was not rejected: %v", err)
	}
	strategy := deployment["spec"].(map[string]any)["strategy"].(map[string]any)
	if text(strategy, "type") != "RollingUpdate" {
		t.Fatal("foreign-owned strategy was modified")
	}
}

func TestKubernetesRefusesWrongTargetUIDAndOwnership(t *testing.T) {
	for _, change := range []string{"cluster", "uid", "owner", "missing", "namespace"} {
		t.Run(change, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			invokeKube(t, c, f, o, "up")
			d := f.objects["apps/v1/Deployment/tools-demo/demo"]
			switch change {
			case "cluster":
				f.cluster = "different-cluster"
			case "uid":
				d.metadata()["uid"] = "replacement"
			case "owner":
				d.metadata()["labels"].(map[string]any)[ownerLabel] = "someone-else"
			case "missing":
				delete(f.objects, reference(d).key())
			case "namespace":
				f.objects["v1/Namespace//tools-demo"].metadata()["uid"] = "replacement"
			}
			for _, operation := range []string{"down", "up"} {
				before := len(f.calls)
				if err := c.KubernetesService(context.Background(), f, operation, "tools/demo", o); err == nil {
					t.Fatalf("%s accepted changed %s", operation, change)
				}
				for _, call := range f.calls[before:] {
					if call.executable == "kubectl" && call.args[5] != "get" && call.args[5] != "config" {
						t.Fatalf("mutated after identity failure: %+v", call)
					}
				}
			}
		})
	}
}

func TestKubernetesConversionAndPreflightFailures(t *testing.T) {
	for _, mode := range []string{"conversion", "malformed", "unsupported", "preflight", "unowned", "changed-set"} {
		t.Run(mode, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			switch mode {
			case "conversion":
				f.convertErr = true
			case "malformed":
				f.generated = "not: [yaml"
			case "unsupported":
				f.generated += "---\napiVersion: apps/v1\nkind: DaemonSet\nmetadata:\n  name: forbidden\n"
			case "preflight":
				f.failDryRun = true
			case "unowned":
				object := kubeObject{"apiVersion": "apps/v1", "kind": "Deployment",
					"metadata": map[string]any{"name": "demo", "namespace": "tools-demo", "uid": "unowned"}}
				f.objects[reference(object).key()] = object
			case "changed-set":
				invokeKube(t, c, f, o, "up")
				f.generated = strings.ReplaceAll(f.generated, "name: settings", "name: renamed")
			}
			before := len(f.calls)
			if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
				t.Fatal("failure accepted")
			}
			for _, call := range f.calls[before:] {
				if call.executable != "kubectl" || call.args[5] == "get" || call.args[5] == "config" || slices.Contains(call.args, "--dry-run=server") {
					continue
				}
				// Only a namespace may be created ahead of full server preflight.
				if mode != "preflight" || call.object == nil || reference(call.object).Kind != "Namespace" {
					t.Fatalf("unexpected mutation on failure: %+v", call)
				}
			}
		})
	}
}

func TestKubernetesInterruptedStartCanRetryAndStop(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.failCreate = "Deployment"
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("write failure accepted")
	}
	invokeKube(t, c, f, o, "down")
	f.failCreate = ""
	invokeKube(t, c, f, o, "up")
	invokeKube(t, c, f, o, "down")
}

func TestKubernetesRejectsIncompleteTargetsAndOperations(t *testing.T) {
	for _, missing := range []string{"context", "kubeconfig", "state", "converter", "operation", "stack", "down-without-receipt"} {
		t.Run(missing, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			operation, stack := "up", "tools/demo"
			switch missing {
			case "context":
				o.Context = ""
			case "kubeconfig":
				o.Kubeconfig = ""
			case "state":
				o.StateDir = ""
			case "converter":
				o.Konverter = ""
			case "operation":
				operation = "restart"
			case "stack":
				stack = "../demo"
			case "down-without-receipt":
				operation = "down"
			}
			if err := c.KubernetesService(context.Background(), f, operation, stack, o); err == nil {
				t.Fatal("invalid request accepted")
			}
			if missing != "down-without-receipt" && len(f.calls) != 0 {
				t.Fatal("invalid request executed commands")
			}
		})
	}
}

func TestKubernetesExistingNamespaceRetainedAndStackLock(t *testing.T) {
	c, f, o := kubeFixture(t)
	namespace := kubeObject{"apiVersion": "v1", "kind": "Namespace",
		"metadata": map[string]any{"name": "tools-demo", "uid": "preexisting", "resourceVersion": "1"}}
	f.objects[reference(namespace).key()] = namespace
	invokeKube(t, c, f, o, "up")
	if f.objects[reference(namespace).key()].metadata()["labels"] != nil {
		t.Fatal("existing namespace was relabeled")
	}
	if err := os.WriteFile(filepath.Join(o.StateDir, "746f6f6c732f64656d6f.json.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	before := len(f.calls)
	if err := c.KubernetesService(context.Background(), f, "down", "tools/demo", o); err == nil || len(f.calls) != before {
		t.Fatal("lock did not prevent operation")
	}
}

// This uses the real converter against public synthetic inputs, while every
// cluster operation remains fake. No Docker daemon or Kubernetes API is used.
func TestKubernetesRealKonverter(t *testing.T) {
	binary := realKonverterBinary(t)
	c, f, o := kubeFixture(t)
	compose := filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml")
	writeFile(t, compose, "name: demo\nservices:\n  demo:\n    image: example.invalid/demo:1\n    restart: always\n")
	config := filepath.Join(c.Root, "converter.yaml")
	// Explicit path-derived namespaces, as in the deployment profile.
	value, _ := json.Marshal(c.DockerStacks)
	writeFile(t, config, "version: 1\nnamespaceRoot: "+string(value)+"\n")
	o.ConverterConfigs = []string{config}
	commands := &realConversion{fake: f, binary: binary}
	for _, operation := range []string{"up", "down", "up"} {
		if err := c.KubernetesService(context.Background(), commands, operation, "tools/demo", o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKubernetesManifestBoundary(t *testing.T) {
	for name, manifest := range map[string]string{
		"empty":             "",
		"system-namespace":  strings.ReplaceAll(generatedFixture, "tools-demo", "kube-system"),
		"default-namespace": strings.ReplaceAll(generatedFixture, "tools-demo", "default"),
		"cross-namespace":   strings.Replace(generatedFixture, "namespace: tools-demo", "namespace: external", 1),
		"duplicate":         generatedFixture + "\n---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: tools-demo\n",
		"missing-replicas":  strings.ReplaceAll(generatedFixture, "  replicas: 1", "  other: 1"),
		"negative-replicas": strings.ReplaceAll(generatedFixture, "replicas: 1", "replicas: -1"),
		"generated-secret":  generatedFixture + "\n---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: forbidden\n  namespace: tools-demo\n",
	} {
		t.Run(name, func(t *testing.T) {
			b := &kubernetesBackend{receipt: stackReceipt{Stack: "tools/demo", Owner: "token"}}
			if _, err := b.decode([]byte(manifest)); err == nil {
				t.Fatal("invalid converter output accepted")
			}
		})
	}
}

func TestKubernetesPrivateStateAndCorruptReceipt(t *testing.T) {
	c, f, o := kubeFixture(t)
	if err := os.Mkdir(o.StateDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("insecure state directory accepted")
	}
	if err := os.Chmod(o.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	invokeKube(t, c, f, o, "up")
	receipts, _ := filepath.Glob(filepath.Join(o.StateDir, "receipts", "tools", "*.json"))
	info, err := os.Stat(receipts[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("receipt is not private")
	}
	if err := os.WriteFile(receipts[0], []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	before := len(f.calls)
	if err := c.KubernetesService(context.Background(), f, "down", "tools/demo", o); err == nil {
		t.Fatal("corrupt receipt accepted")
	}
	if len(f.calls) != before+2 || f.calls[before].args[5] != "config" || f.calls[before+1].args[5] != "get" {
		t.Fatal("corrupt receipt caused a mutation")
	}
}

func TestKubernetesExplicitMigrationPreservesReplicas(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = strings.ReplaceAll(f.generated, "replicas: 1", "replicas: 3")
	invokeKube(t, c, f, o, "up")
	// Initial labctl-create ownership can be migrated without treating
	// generic kubectl manager names as proof of ownership.
	f.generated = strings.ReplaceAll(f.generated, "replicas: 3", "replicas: 5")
	invokeKube(t, c, f, o, "up")
	if !slices.Equal(f.applyReplicas, []any{float64(3)}) {
		t.Fatalf("intermediate apply changed replicas: %v", f.applyReplicas)
	}
	if f.objects["apps/v1/Deployment/tools-demo/demo"]["spec"].(map[string]any)["replicas"] != float64(5) {
		t.Fatal("final scale failed")
	}
}

func TestKubernetesOwnershipMigrationFailureStopsBeforeApply(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	f.failOwnership = true
	before := len(f.calls)
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if err == nil || !strings.Contains(err.Error(), "precondition") {
		t.Fatalf("migration accepted failed precondition: %v", err)
	}
	applies := 0
	for _, call := range f.calls[before:] {
		if call.object != nil && call.args[5] == "apply" && !slices.Contains(call.args, "--dry-run=server") {
			applies++
		}
	}
	if applies != 0 {
		t.Fatalf("applied after migration failure: %d writes", applies)
	}
}

func TestKubernetesPinsAndRemovesPrivateTarget(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	snapshot := ""
	resolutions := 0
	for _, call := range f.calls {
		if call.executable != "kubectl" {
			continue
		}
		if call.args[5] == "config" {
			resolutions++
			continue
		}
		if snapshot == "" {
			snapshot = call.args[1]
		}
		if call.args[1] != snapshot || snapshot == o.Kubeconfig {
			t.Fatal("target changed within operation")
		}
	}
	if resolutions != 1 {
		t.Fatal("target resolved more than once")
	}
	if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private target snapshot not removed")
	}
}

func TestKubernetesDoesNotImplicitlyMigrateForeignAnnotationOwner(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	object := f.objects["v1/ConfigMap/tools-demo/settings"]
	object.metadata()["managedFields"] = append(object.metadata()["managedFields"].([]any), map[string]any{
		"manager": "foreign", "operation": "Update", "apiVersion": "v1", "fieldsType": "FieldsV1",
		"fieldsV1": map[string]any{"f:metadata": map[string]any{"f:annotations": map[string]any{
			"f:kubectl.kubernetes.io/last-applied-configuration": map[string]any{},
		}}},
	})
	before := len(f.calls)
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if err == nil || !strings.Contains(err.Error(), "last-applied owner") {
		t.Fatalf("accepted implicit foreign migration: %v", err)
	}
	for _, call := range f.calls[before:] {
		if call.executable == "kubectl" && call.args[5] == "apply" && !slices.Contains(call.args, "--dry-run=server") {
			t.Fatal("performed real apply with foreign migration owner")
		}
	}
}

func TestKubernetesCreatedNamespaceCannotBeReplacedBeforeVerification(t *testing.T) {
	c, f, o := kubeFixture(t)
	createdUID := ""
	f.afterCreate = func(object kubeObject) {
		if reference(object).Kind == "Namespace" {
			createdUID = text(object.metadata(), "uid")
			object.metadata()["uid"] = "replacement"
		}
	}
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if err == nil || !strings.Contains(err.Error(), "UID changed") {
		t.Fatalf("accepted replacement namespace: %v", err)
	}
	paths, _ := filepath.Glob(filepath.Join(o.StateDir, "receipts", "tools", "*.json"))
	data, _ := os.ReadFile(paths[0])
	var receipt stackReceipt
	_ = json.Unmarshal(data, &receipt)
	if receipt.Resources[0].UID != createdUID || len(f.objects) != 1 {
		t.Fatal("creation identity lost or workloads started in replacement namespace")
	}
}

func TestKubernetesRejectsStructurallyIncompleteReceipts(t *testing.T) {
	for _, mode := range []string{"namespace-only", "deployment-only", "duplicate", "cross-namespace"} {
		t.Run(mode, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			invokeKube(t, c, f, o, "up")
			paths, _ := filepath.Glob(filepath.Join(o.StateDir, "receipts", "tools", "*.json"))
			data, _ := os.ReadFile(paths[0])
			var receipt stackReceipt
			_ = json.Unmarshal(data, &receipt)
			switch mode {
			case "namespace-only":
				receipt.Resources = receipt.Resources[:1]
			case "deployment-only":
				receipt.Resources = receipt.Resources[len(receipt.Resources)-1:]
			case "duplicate":
				receipt.Resources = append(receipt.Resources, receipt.Resources[0])
			case "cross-namespace":
				receipt.Resources[len(receipt.Resources)-1].Namespace = "foreign"
			}
			data, _ = json.Marshal(receipt)
			if err := os.WriteFile(paths[0], data, 0600); err != nil {
				t.Fatal(err)
			}
			before := len(f.calls)
			if err := c.KubernetesService(context.Background(), f, "down", "tools/demo", o); err == nil {
				t.Fatal("malformed receipt accepted")
			}
			for _, call := range f.calls[before:] {
				if call.args[5] != "config" && call.args[5] != "get" {
					t.Fatal("mutated from malformed receipt")
				}
			}
		})
	}
}

func TestKubernetesTrackedApplications(t *testing.T) {
	binary := realKonverterBinary(t)
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate repository fixtures")
	}
	repository := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	for _, stack := range []string{"tools/cyberchef", "tools/openspeedtest", "automation/mosquitto", "media/audio/navidrome"} {
		t.Run(stack, func(t *testing.T) {
			c, f, options := kubeFixture(t)
			c.DockerStacks = filepath.Join(repository, "docker")
			_, name, _ := splitStack(stack)
			compose := filepath.Join(c.DockerStacks, stack, name+".yaml")
			before, err := os.ReadFile(compose)
			if err != nil {
				t.Fatal(err)
			}
			config := map[string]any{
				"version": 1, "namespace": "labctl-test-" + name,
				"traefik": map[string]any{"namespace": "kube-system", "podSelector": map[string]string{"app.kubernetes.io/name": "traefik"}},
			}
			options.Environment = []string{"MYDOMAIN=labctl-test.invalid", "DOCKER_VOLUMES=/srv/labctl-test",
				"STORAGE_MEDIA=/srv/labctl-test-media", "TIMEZONE=UTC", "PUID=1000", "PGID=1000"}
			switch name {
			case "openspeedtest":
				config["workloadOverrides"] = map[string]any{name: map[string]any{
					"routerMiddlewares": map[string]string{name: "localaccess@file"},
				}}
			case "mosquitto", "navidrome":
				binds := map[string]string{"/srv/labctl-test/navidrome": "navidrome-data",
					"/srv/labctl-test-media/music": "navidrome-music"}
				if name == "mosquitto" {
					binds = map[string]string{"/srv/labctl-test/mosquitto/data": "mosquitto-data",
						"/srv/labctl-test/mosquitto/log": "mosquitto-log"}
					options.EmbeddedApplicationLogging = true
					config["workloadOverrides"] = map[string]any{name: map[string]any{"omitPublishedPorts": true}}
				}
				config["storage"] = map[string]any{"createClaims": true, "defaultSize": "256Mi",
					"storageClass": "local-path", "bindClaims": binds}
			}
			path := filepath.Join(c.Root, "converter.json")
			data, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, string(data))
			options.ConverterConfigs = []string{path}
			commands := &realConversion{fake: f, binary: binary}
			identities := map[string]string{}
			for i, operation := range []string{"up", "down", "up"} {
				if err := c.KubernetesService(context.Background(), commands, operation, stack, options); err != nil {
					t.Fatal(err)
				}
				for key, object := range f.objects {
					uid := text(object.metadata(), "uid")
					if i == 0 {
						identities[key] = uid
					} else if identities[key] != uid {
						t.Fatalf("resource replaced during stop/resume: %s", key)
					}
					r := reference(object)
					if r.Kind == "Service" && text(object["spec"].(map[string]any), "type") != "ClusterIP" {
						t.Fatal("isolated fixture exposes a published Service")
					}
					if r.workload() {
						spec := object["spec"].(map[string]any)
						template := spec["template"].(map[string]any)["spec"].(map[string]any)
						if volumes, ok := template["volumes"].([]any); ok {
							for _, volume := range volumes {
								if volume.(map[string]any)["hostPath"] != nil {
									t.Fatal("isolated fixture references host data")
								}
							}
						}
					}
				}
			}
			after, err := os.ReadFile(compose)
			if err != nil || string(before) != string(after) {
				t.Fatal("tracked Compose input changed")
			}
		})
	}
}

func realKonverterBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("KONVERTER_BIN")
	if binary == "" {
		t.Skip("set an absolute KONVERTER_BIN to exercise real conversion")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("KONVERTER_BIN must be absolute")
	}
	return binary
}

type realConversion struct {
	fake   Commands
	binary string
}

func (r *realConversion) Run(ctx context.Context, executable string, invocation Invocation) error {
	if executable == "converter" {
		command := exec.CommandContext(ctx, r.binary, invocation.Args...)
		command.Stdout, command.Stderr = invocation.Stdout, invocation.Stderr
		return command.Run()
	}
	return r.fake.Run(ctx, executable, invocation)
}
