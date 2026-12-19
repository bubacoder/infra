package labctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type secretCollisionCommands struct {
	*fakeKubernetes
	injected bool
}

func TestMountedSecretConsumers(t *testing.T) {
	var object kubeObject
	input := `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"app","namespace":"test"},"spec":{"template":{"spec":{"volumes":[{"name":"credentials","secret":{"secretName":"shared","items":[{"key":"password","path":"value"},{"key":"other","path":"other"}]}}],"containers":[{"name":"app","volumeMounts":[{"name":"credentials","mountPath":"/run/secrets/password","subPath":"value","readOnly":true}]}]}}}}`
	if err := json.Unmarshal([]byte(input), &object); err != nil {
		t.Fatal(err)
	}
	files := map[string]map[string]string{"shared": {"password": "unused"}}
	if err := validateManagedSecretConsumers([]kubeObject{object}, files); err != nil {
		t.Fatal(err)
	}
	files["shared"]["other"] = "unused"
	if err := validateManagedSecretConsumers([]kubeObject{object}, files); err == nil {
		t.Fatal("unmounted projected key was accepted")
	}
	if !unsupportedSecretUse(object["spec"], "shared") {
		t.Fatal("mounted Secret must continue to block retirement")
	}
}

func TestMountedSecretRotationUpdatesAllConsumers(t *testing.T) {
	var first kubeObject
	input := `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"first","namespace":"test"},"spec":{"template":{"metadata":{},"spec":{"volumes":[{"name":"credentials","secret":{"secretName":"shared","items":[{"key":"password","path":"value"}]}}],"containers":[{"name":"app","volumeMounts":[{"name":"credentials","mountPath":"/run/secrets/password","subPath":"value","readOnly":true}]}]}}}}`
	if err := json.Unmarshal([]byte(input), &first); err != nil {
		t.Fatal(err)
	}
	var second kubeObject
	if err := json.Unmarshal([]byte(strings.Replace(input, `"name":"first"`, `"name":"second"`, 1)), &second); err != nil {
		t.Fatal(err)
	}
	secret := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "shared", "namespace": "test", "annotations": map[string]any{},
	}, "data": map[string]any{"password": "bmV3"}}
	live := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "shared", "namespace": "test", "annotations": map[string]any{secretRevisionAnnotation: strings.Repeat("a", 32)},
	}, "data": map[string]any{"password": "b2xk"}}
	if err := prepareSecretRollouts([]kubeObject{secret, first, second}, map[string]kubeObject{reference(secret).key(): live}, nil); err != nil {
		t.Fatal(err)
	}
	revision := text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation)
	if revision == strings.Repeat("a", 32) {
		t.Fatal("changed Secret retained its old revision")
	}
	for _, workload := range []kubeObject{first, second} {
		spec := workload["spec"].(map[string]any)
		template := spec["template"].(map[string]any)
		metadata := template["metadata"].(map[string]any)
		annotations := metadata["annotations"].(map[string]any)
		if len(annotations) != 1 {
			t.Fatal("mounted consumer has no rollout annotation")
		}
		for _, value := range annotations {
			if value != revision {
				t.Fatal("mounted consumer has incorrect rollout revision")
			}
		}
	}
}

func (c *secretCollisionCommands) Run(ctx context.Context, executable string, in Invocation) error {
	if executable == "kubectl" && len(in.Args) > 5 && in.Args[5] == "create" &&
		in.Stdin != nil && !c.injected && !strings.Contains(strings.Join(in.Args, " "), "--dry-run=server") {
		data, err := io.ReadAll(in.Stdin)
		if err != nil {
			return err
		}
		in.Stdin = bytes.NewReader(data)
		var object kubeObject
		if err := json.Unmarshal(data, &object); err != nil {
			return err
		}
		if reference(object).Kind == "Secret" {
			object.metadata()["uid"] = "collision-uid"
			object.metadata()["resourceVersion"] = "collision-version"
			c.objects[reference(object).key()] = object
			c.injected = true
		}
	}
	return c.fakeKubernetes.Run(ctx, executable, in)
}

func TestOnboardCollisionRetryRefusesUIDLessSecret(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	commands := &secretCollisionCommands{fakeKubernetes: f}
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil || !commands.injected {
		t.Fatal("expected a concurrent create collision")
	}
	before := len(f.calls)
	err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o)
	if err == nil || !strings.Contains(err.Error(), "without a recorded UID") {
		t.Fatalf("retry did not refuse ambiguous Secret identity: %v", err)
	}
	for _, call := range f.calls[before:] {
		if call.executable == "kubectl" && len(call.args) > 5 &&
			(call.args[5] == "apply" || call.args[5] == "create" || call.args[5] == "patch") {
			t.Fatal("retry mutated resources")
		}
	}
	receipt, err := os.ReadFile(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
	if err != nil || !bytes.Contains(receipt, []byte(`"name": "app-secret"`)) || bytes.Contains(receipt, []byte("collision-uid")) {
		t.Fatal("ambiguous receipt was not retained without the unverified UID")
	}
	if err := c.KubernetesService(context.Background(), commands, "down", "tools/demo", o); err == nil ||
		!strings.Contains(err.Error(), "without a recorded UID") {
		t.Fatal("down accepted an ambiguous Secret identity")
	}
}

func TestSecretRejectsGenericKubectlFieldOwnership(t *testing.T) {
	for _, manager := range []string{"kubectl", "kubectl-client-side-apply"} {
		t.Run(manager, func(t *testing.T) {
			c, f, o := kubeFixture(t)
			f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
			path := filepath.Join(t.TempDir(), "secret")
			if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
				t.Fatal(err)
			}
			o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
			invokeKube(t, c, f, o, "up")
			secret := f.objects["v1/Secret/tools-demo/app-secret"]
			secret.metadata()["managedFields"] = append(secret.metadata()["managedFields"].([]any), map[string]any{
				"manager": manager, "operation": "Update", "apiVersion": "v1", "fieldsType": "FieldsV1",
				"fieldsV1": map[string]any{"f:data": map[string]any{"f:foreign-key": map[string]any{}}},
			})
			before := len(f.calls)
			err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
			if err == nil || !strings.Contains(err.Error(), "generic kubectl field ownership") {
				t.Fatalf("ambiguous owner accepted: %v", err)
			}
			for _, call := range f.calls[before:] {
				if call.executable == "kubectl" && len(call.args) > 5 &&
					(call.args[5] == "apply" || call.args[5] == "create" || call.args[5] == "patch") {
					t.Fatal("ambiguous ownership caused a write")
				}
			}
		})
	}
}

type retirementCommands struct {
	*fakeKubernetes
	items       []map[string]any
	fail        bool
	volumes     []map[string]any
	failVolumes bool
}

func TestRetirementRejectsHistoricalConsumers(t *testing.T) {
	for _, tc := range []struct {
		name, apiVersion, kind string
		status                 map[string]any
	}{
		{"zero-replica ReplicaSet", "apps/v1", "ReplicaSet", map[string]any{"replicas": float64(0)}},
		{"completed Job", "batch/v1", "Job", map[string]any{"succeeded": float64(1), "conditions": []any{
			map[string]any{"type": "Complete", "status": "True"},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := &retirementCommands{items: []map[string]any{{
				"apiVersion": tc.apiVersion, "kind": tc.kind,
				"metadata": map[string]any{"name": "historical", "namespace": "demo"},
				"spec": map[string]any{"replicas": float64(0), "template": map[string]any{
					"spec": map[string]any{"containers": []any{map[string]any{"env": []any{
						map[string]any{"valueFrom": map[string]any{"secretKeyRef": map[string]any{
							"name": "credentials", "key": "old",
						}}},
					}}}},
				}},
				"status": tc.status,
			}}}
			b := &kubernetesBackend{commands: commands, options: KubernetesOptions{
				RetireSecretKeys: map[string][]string{"credentials": {"old"}},
			}}
			objects := []kubeObject{{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "demo"}}}
			if err := b.checkRetirementConsumers(context.Background(), objects); err == nil {
				t.Fatal("historical consumer did not block retirement")
			}
		})
	}
}

func TestRetirementRejectsUnrelatedZeroReplicaWorkload(t *testing.T) {
	secret := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "credentials", "namespace": "demo", "annotations": map[string]any{},
	}, "data": map[string]any{}}
	old := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "credentials", "namespace": "demo",
	}, "data": map[string]any{"old": "b2xk"}}
	workload := kubeObject{"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "unrelated", "namespace": "demo", "generation": float64(1)},
		"spec": map[string]any{"replicas": float64(0), "template": map[string]any{"spec": map[string]any{
			"containers": []any{map[string]any{"name": "unrelated"}},
		}}},
		"status": map[string]any{"observedGeneration": float64(1)},
	}
	live := map[string]kubeObject{reference(old).key(): old, reference(workload).key(): workload}
	if err := prepareSecretRollouts([]kubeObject{secret, workload}, live, map[string][]string{"credentials": {"old"}}); err == nil {
		t.Fatal("zero-replica workload did not block retirement")
	}
	if _, ok := old["data"].(map[string]any)["old"]; !ok {
		t.Fatal("refusal changed live Secret data")
	}
}

func (c *retirementCommands) Run(ctx context.Context, executable string, in Invocation) error {
	if executable == "kubectl" && len(in.Args) > 6 && in.Args[5] == "get" && in.Args[6] == "persistentvolumes" {
		if c.failVolumes {
			return errors.New("list forbidden")
		}
		items := c.volumes
		if items == nil {
			items = []map[string]any{}
		}
		return json.NewEncoder(in.Stdout).Encode(map[string]any{"kind": "PersistentVolumeList", "items": items})
	}
	if executable == "kubectl" && len(in.Args) > 6 && in.Args[5] == "get" &&
		strings.HasPrefix(in.Args[6], "pods,replicationcontrollers,") {
		if c.fail {
			return errors.New("list forbidden")
		}
		items := c.items
		if items == nil {
			items = []map[string]any{}
		}
		return json.NewEncoder(in.Stdout).Encode(map[string]any{"kind": "List", "items": items})
	}
	return c.fakeKubernetes.Run(ctx, executable, in)
}

func TestRetirementInspectsCSIClusterVolumes(t *testing.T) {
	fields := []string{"controllerPublishSecretRef", "nodeStageSecretRef", "nodePublishSecretRef", "controllerExpandSecretRef", "nodeExpandSecretRef"}
	objects := []kubeObject{{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "demo"}}}
	for _, field := range fields {
		for _, tc := range []struct {
			name, namespace, secret string
			block                   bool
		}{
			{"matching", "demo", "credentials", true},
			{"other namespace", "other", "credentials", false},
			{"other secret", "demo", "other", false},
			{"missing namespace", "", "credentials", true},
			{"missing name", "demo", "", true},
		} {
			t.Run(field+"/"+tc.name, func(t *testing.T) {
				commands := &retirementCommands{volumes: []map[string]any{{
					"metadata": map[string]any{"name": "volume"},
					"spec":     map[string]any{"csi": map[string]any{field: map[string]any{"name": tc.secret, "namespace": tc.namespace}}},
				}}}
				b := &kubernetesBackend{commands: commands, options: KubernetesOptions{RetireSecretKeys: map[string][]string{"credentials": {"old"}}}}
				err := b.checkRetirementConsumers(context.Background(), objects)
				if (err != nil) != tc.block {
					t.Fatalf("unexpected result: %v", err)
				}
			})
		}
	}
	commands := &retirementCommands{failVolumes: true}
	b := &kubernetesBackend{commands: commands, options: KubernetesOptions{RetireSecretKeys: map[string][]string{"credentials": {"old"}}}}
	if err := b.checkRetirementConsumers(context.Background(), objects); err == nil {
		t.Fatal("PV list permission failure did not block retirement")
	}
}

func TestRetirementInspectsInTreePVSecrets(t *testing.T) {
	objects := []kubeObject{{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "demo"}}}
	for _, source := range []string{"rbd", "iscsi", "cinder", "cephfs", "flexVolume", "scaleIO", "storageos", "azureFile"} {
		for _, tc := range []struct {
			name, namespace, secret string
			block                   bool
		}{
			{"matching", "demo", "credentials", true},
			{"other namespace", "other", "credentials", false},
			{"other secret", "demo", "other", false},
			{"missing namespace", "", "credentials", true},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				fields := map[string]any{"secretRef": map[string]any{"name": tc.secret, "namespace": tc.namespace}}
				if source == "azureFile" {
					fields = map[string]any{"secretName": tc.secret, "secretNamespace": tc.namespace}
				}
				commands := &retirementCommands{volumes: []map[string]any{{
					"metadata": map[string]any{"name": "volume"},
					"spec":     map[string]any{source: fields},
				}}}
				b := &kubernetesBackend{commands: commands, options: KubernetesOptions{RetireSecretKeys: map[string][]string{"credentials": {"old"}}}}
				if err := b.checkRetirementConsumers(context.Background(), objects); (err != nil) != tc.block {
					t.Fatalf("unexpected result: %v", err)
				}
			})
		}
	}
}

func TestFinalKeyRetirementRetainsSecretAndReceipt(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	invokeKube(t, c, f, o, "up")
	uid := text(f.objects["v1/Secret/tools-demo/app-secret"].metadata(), "uid")
	// First roll out the workload without the old reference while retaining
	// the Secret and all keys.
	f.generated = generatedFixture
	o.SecretFiles = nil
	invokeKube(t, c, f, o, "up")
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	deployment.metadata()["generation"] = float64(1)
	deployment["status"] = map[string]any{"observedGeneration": float64(1), "replicas": float64(1), "updatedReplicas": float64(1), "availableReplicas": float64(1)}
	o.RetireSecretKeys = map[string][]string{"app-secret": {"token"}}
	commands := &retirementCommands{fakeKubernetes: f, fail: true}
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil {
		t.Fatal("retirement accepted without consumer inspection")
	}
	commands.fail = false
	commands.failVolumes = true
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil {
		t.Fatal("retirement accepted without cluster PV inspection")
	}
	if _, ok := f.objects["v1/Secret/tools-demo/app-secret"]["data"].(map[string]any)["token"]; !ok {
		t.Fatal("failed PV inspection removed key")
	}
	commands.failVolumes = false
	commands.items = []map[string]any{{"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "external", "namespace": "tools-demo"}, "spec": map[string]any{
			"containers": []any{map[string]any{"env": []any{map[string]any{
				"valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "app-secret", "key": "token"}},
			}}}},
		}}}
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil {
		t.Fatal("retirement accepted an external consumer")
	}
	if _, ok := f.objects["v1/Secret/tools-demo/app-secret"]["data"].(map[string]any)["token"]; !ok {
		t.Fatal("failed retirement removed key")
	}
	commands.items = nil
	f.failCreate = "Deployment"
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err == nil {
		t.Fatal("injected post-Secret failure was accepted")
	}
	f.failCreate = ""
	if len(f.objects["v1/Secret/tools-demo/app-secret"]["data"].(map[string]any)) != 0 {
		t.Fatal("expected Secret update before injected failure")
	}
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err != nil {
		t.Fatal(err)
	}
	secret := f.objects["v1/Secret/tools-demo/app-secret"]
	if text(secret.metadata(), "uid") != uid || len(secret["data"].(map[string]any)) != 0 {
		t.Fatal("final retirement did not preserve the empty Secret identity")
	}
	revision := text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation)
	// Kubernetes may omit empty data from a GET response.
	delete(secret, "data")
	o.RetireSecretKeys = nil
	invokeKube(t, c, f, o, "up")
	secret = f.objects["v1/Secret/tools-demo/app-secret"]
	if text(secret.metadata(), "uid") != uid || text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation) != revision {
		t.Fatal("empty Secret identity or revision changed on retry")
	}
	receipt, err := os.ReadFile(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
	if err != nil || !bytes.Contains(receipt, []byte(`"name": "app-secret"`)) {
		t.Fatal("retained Secret missing from receipt")
	}
}

func TestManagedSecretLifecycle(t *testing.T) {
	c, f, o := kubeFixture(t)
	var output bytes.Buffer
	c.Out, c.Err = &output, &output
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef:
                  name: app-secret
                  key: token
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic-first-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	invokeKube(t, c, f, o, "up")
	secret := f.objects["v1/Secret/tools-demo/app-secret"]
	if secret == nil {
		t.Fatal("secret not created")
	}
	first := text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation)
	if first == "" {
		t.Fatal("missing revision")
	}
	receipt, err := os.ReadFile(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("synthetic-first-value"))
	if bytes.Contains(receipt, []byte("synthetic-first-value")) || bytes.Contains(receipt, []byte(encoded)) ||
		strings.Contains(output.String(), "synthetic-first-value") || strings.Contains(output.String(), encoded) || strings.Contains(output.String(), path) {
		t.Fatal("secret or path leaked")
	}
	invokeKube(t, c, f, o, "up")
	secret = f.objects["v1/Secret/tools-demo/app-secret"]
	if got := text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation); got != first {
		t.Fatal("unchanged Secret revision changed")
	}
	invokeKube(t, c, f, o, "down")
	if f.objects["v1/Secret/tools-demo/app-secret"] == nil {
		t.Fatal("down removed Secret")
	}
	if err := os.WriteFile(path, []byte("synthetic-second-value"), 0600); err != nil {
		t.Fatal(err)
	}
	invokeKube(t, c, f, o, "up")
	secret = f.objects["v1/Secret/tools-demo/app-secret"]
	second := text(secret.metadata()["annotations"].(map[string]any), secretRevisionAnnotation)
	if second == "" || second == first {
		t.Fatal("rotation did not change revision")
	}
	deployment := f.objects["apps/v1/Deployment/tools-demo/demo"]
	data, err := json.Marshal(deployment)
	if err != nil || !bytes.Contains(data, []byte(second)) || bytes.Contains(data, []byte("synthetic-second-value")) {
		t.Fatal("workload revision missing or contains secret")
	}
	// A retry after a Secret update but before a Deployment update must reuse
	// the committed Secret revision, not generate a new one or skip rollout.
	objects, err := bDecodeForTest(f.generated, o.SecretFiles, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareSecretRollouts(objects, f.objects, nil); err != nil {
		t.Fatal(err)
	}
	for _, object := range objects {
		if reference(object).workload() {
			data, _ := json.Marshal(object)
			if !bytes.Contains(data, []byte(second)) {
				t.Fatal("retry lost committed Secret revision")
			}
		}
	}
}

func TestSecretCreatePersistsUIDBeforeFailedGet(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	f.afterCreate = func(object kubeObject) {
		if reference(object).Kind == "Secret" {
			f.failSecretGet = true
		}
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("expected post-create GET failure")
	}
	secret := f.objects["v1/Secret/tools-demo/app-secret"]
	receipt, err := os.ReadFile(filepath.Join(o.StateDir, "receipts", "tools", "demo.json"))
	if err != nil || secret == nil || !bytes.Contains(receipt, []byte(text(secret.metadata(), "uid"))) {
		t.Fatal("created Secret UID was not saved before GET")
	}
	f.afterCreate = nil
	invokeKube(t, c, f, o, "up")
}

func TestRetirementDetectsCSISecretReference(t *testing.T) {
	pod := map[string]any{"spec": map[string]any{"volumes": []any{
		map[string]any{"csi": map[string]any{"nodePublishSecretRef": map[string]any{"name": "app-secret"}}},
	}}}
	if !unsupportedSecretUse(pod, "app-secret") || unsupportedSecretUse(pod, "other") {
		t.Fatal("CSI whole-Secret reference not detected correctly")
	}
	keyRef := map[string]any{"secretKeyRef": map[string]any{"name": "app-secret", "key": "other"}}
	if unsupportedSecretUse(keyRef, "app-secret") || retiredSecretReference(keyRef, "app-secret", []string{"retired"}) {
		t.Fatal("different explicit key reference incorrectly blocked")
	}
}

func TestSecretOwnershipPatchRejectsConcurrentDataChange(t *testing.T) {
	c, f, o := kubeFixture(t)
	var output bytes.Buffer
	c.Out, c.Err = &output, &output
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	invokeKube(t, c, f, o, "up")
	secret := f.objects["v1/Secret/tools-demo/app-secret"]
	secret["data"].(map[string]any)["unconfigured"] = "cHJpdmF0ZQ=="
	changed := false
	f.afterPatch = func(object kubeObject, patchPath string) {
		if reference(object).Kind == "Secret" && patchPath == "/metadata/managedFields" {
			delete(object["data"].(map[string]any), "unconfigured")
			object.metadata()["resourceVersion"] = "concurrent-version"
			changed = true
		}
	}
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if !changed || err == nil {
		t.Fatal("concurrent Secret update was not rejected")
	}
	if _, exists := secret["data"].(map[string]any)["unconfigured"]; exists {
		t.Fatal("concurrently removed key was restored")
	}
	if strings.Contains(output.String(), "cHJpdmF0ZQ==") ||
		strings.Contains(output.String(), base64.StdEncoding.EncodeToString([]byte("synthetic-secret"))) ||
		strings.Contains(err.Error(), "cHJpdmF0ZQ==") {
		t.Fatal("Secret contents leaked in diagnostics")
	}
}

func TestOnboardRejectsExistingSecret(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	existing := kubeObject{"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "app-secret", "namespace": "tools-demo", "uid": "foreign"},
		"data":     map[string]any{"token": "Zm9yZWlnbg=="}}
	f.objects[reference(existing).key()] = existing
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("existing Secret was adopted")
	}
	if f.objects[reference(existing).key()].metadata()["uid"] != "foreign" {
		t.Fatal("existing Secret was changed")
	}
}

func bDecodeForTest(generated string, files map[string]map[string]string, c *Controller) ([]kubeObject, error) {
	b := &kubernetesBackend{controller: c, options: KubernetesOptions{SecretFiles: files}, receipt: stackReceipt{Stack: "tools/demo", Owner: "test-owner"}}
	objects, err := b.decode([]byte(generated))
	if err != nil {
		return nil, err
	}
	return b.addManagedSecrets(objects)
}

func TestSecretInputsFailBeforeWrites(t *testing.T) {
	c, f, o := kubeFixture(t)
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": filepath.Join(t.TempDir(), "missing")}}
	err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o)
	if err == nil {
		t.Fatal("missing file accepted")
	}
	if len(f.objects) != 0 {
		t.Fatal("secret failure mutated cluster")
	}
}

func TestOnboardSecretIntoExistingReceipt(t *testing.T) {
	c, f, o := kubeFixture(t)
	invokeKube(t, c, f, o, "up")
	f.generated = strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    metadata: {}
    spec:
      containers:
        - name: demo
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef: {name: app-secret, key: token}
`, 1)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	o.SecretFiles = map[string]map[string]string{"app-secret": {"token": path}}
	// A receipt is written before creation, so a failed create is retryable.
	f.failCreate = "Secret"
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
		t.Fatal("injected Secret create failure was accepted")
	}
	f.failCreate = ""
	invokeKube(t, c, f, o, "up")
	invokeKube(t, c, f, o, "up")
	if f.objects["v1/Secret/tools-demo/app-secret"] == nil {
		t.Fatal("Secret was not onboarded")
	}
}

func TestRetirementRejectsLiveReferenceRemovedFromDesired(t *testing.T) {
	secret := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "credentials", "namespace": "demo", "annotations": map[string]any{},
	}, "data": map[string]any{"new": "bmV3"}}
	old := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "credentials", "namespace": "demo",
	}, "data": map[string]any{"old": "b2xk"}}
	workload := func(env []any) kubeObject {
		return kubeObject{"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": "app", "namespace": "demo", "generation": float64(1)},
			"status":   map[string]any{"observedGeneration": float64(1), "updatedReplicas": float64(1), "availableReplicas": float64(1), "replicas": float64(1)},
			"spec": map[string]any{"replicas": float64(1), "template": map[string]any{"spec": map[string]any{
				"containers": []any{map[string]any{"env": env}},
			}}},
		}
	}
	desired := workload(nil)
	actual := workload([]any{map[string]any{"valueFrom": map[string]any{
		"secretKeyRef": map[string]any{"name": "credentials", "key": "old"},
	}}})
	live := map[string]kubeObject{reference(old).key(): old, reference(actual).key(): actual}
	if err := prepareSecretRollouts([]kubeObject{secret, desired}, live, map[string][]string{"credentials": {"old"}}); err == nil {
		t.Fatal("retired key still referenced by live workload")
	}
	actual = workload([]any{map[string]any{"valueFrom": map[string]any{
		"secretKeyRef": map[string]any{"name": "credentials", "key": "new"},
	}}})
	live[reference(actual).key()] = actual
	if err := prepareSecretRollouts([]kubeObject{secret, desired}, live, map[string][]string{"credentials": {"old"}}); err != nil {
		t.Fatalf("retirement with an unrelated live key: %v", err)
	}
}

func TestSecretKeyRetirement(t *testing.T) {
	newSecret := func() kubeObject {
		return kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
			"name": "app-credentials", "namespace": "tools-demo", "annotations": map[string]any{},
		}, "data": map[string]any{"NEW_KEY": "bmV3"}}
	}
	current := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "app-credentials", "namespace": "tools-demo",
	}, "data": map[string]any{"legacy-key": "b2xk"}}
	live := map[string]kubeObject{reference(current).key(): current}
	withRetention := newSecret()
	if err := prepareSecretRollouts([]kubeObject{withRetention}, live, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := withRetention["data"].(map[string]any)["legacy-key"]; !ok {
		t.Fatal("unconfigured old key was discarded")
	}
	withRetirement := newSecret()
	if err := prepareSecretRollouts([]kubeObject{withRetirement}, live, map[string][]string{"app-credentials": {"legacy-key"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := withRetirement["data"].(map[string]any)["legacy-key"]; ok {
		t.Fatal("requested retirement was not applied")
	}
	if err := prepareSecretRollouts([]kubeObject{newSecret()}, live, map[string][]string{"app-credentials": {"NEW_KEY"}}); err == nil {
		t.Fatal("retired a configured key")
	}
}

func TestRetirementRequiresReadyReplacement(t *testing.T) {
	secret := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "app-credentials", "namespace": "demo", "annotations": map[string]any{},
	}, "data": map[string]any{"NEW_KEY": "bmV3"}}
	old := kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "app-credentials", "namespace": "demo",
	}, "data": map[string]any{"old-key": "b2xk"}}
	workload := func(key string, ready bool) kubeObject {
		available := float64(0)
		if ready {
			available = 1
		}
		return kubeObject{"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": "app", "namespace": "demo", "generation": float64(1)},
			"spec": map[string]any{"replicas": float64(1), "template": map[string]any{
				"metadata": map[string]any{}, "spec": map[string]any{"containers": []any{
					map[string]any{"env": []any{map[string]any{"valueFrom": map[string]any{
						"secretKeyRef": map[string]any{"name": "app-credentials", "key": key},
					}}}},
				}},
			}},
			"status": map[string]any{"observedGeneration": float64(1), "replicas": float64(1), "updatedReplicas": float64(1), "availableReplicas": available},
		}
	}
	desired := workload("NEW_KEY", true)
	live := map[string]kubeObject{reference(old).key(): old}
	retire := map[string][]string{"app-credentials": {"old-key"}}
	live[reference(desired).key()] = workload("old-key", true)
	if err := prepareSecretRollouts([]kubeObject{secret, desired}, live, retire); err == nil {
		t.Fatal("retired a key still referenced by the live deployment")
	}
	live[reference(desired).key()] = workload("NEW_KEY", false)
	if err := prepareSecretRollouts([]kubeObject{secret, desired}, live, retire); err == nil {
		t.Fatal("retired a key before the rollout became available")
	}
	live[reference(desired).key()] = workload("NEW_KEY", true)
	if err := prepareSecretRollouts([]kubeObject{secret, desired}, live, retire); err != nil {
		t.Fatal(err)
	}
}

func TestRetirementRejectsNonEnvironmentSecretReferences(t *testing.T) {
	for _, value := range []any{
		map[string]any{"secret": map[string]any{"secretName": "credentials"}},
		map[string]any{"secretRef": map[string]any{"name": "credentials"}},
		map[string]any{"imagePullSecrets": []any{map[string]any{"name": "credentials"}}},
	} {
		if !unsupportedSecretUse(value, "credentials") {
			t.Fatal("non-environment Secret use was not detected")
		}
	}
	if unsupportedSecretUse(map[string]any{"secretKeyRef": map[string]any{"name": "credentials", "key": "VALUE"}}, "credentials") {
		t.Fatal("ordinary environment reference was rejected")
	}
}

func TestSecretConventionResolution(t *testing.T) {
	settings := kubernetesSettings{Secrets: map[string]secretFileReference{
		"APP_PASSWORD": {File: "secrets/app"},
	}}
	if err := settings.validate(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	resolved := resolveKubernetesSettings(dir, kubernetesSettings{}, settings, KubernetesOptions{})
	compose := filepath.Join(t.TempDir(), "compose.yaml")
	writeFile(t, compose, "services:\n  app:\n    environment:\n      APP_PASSWORD: ${OTHER}\n")
	if err := resolveComposeSecrets(compose, dir, nil, settings.Secrets, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.SecretFiles["app-credentials"]["APP_PASSWORD"] != filepath.Join(dir, "secrets/app") ||
		resolved.SecretEnvironment["app"]["APP_PASSWORD"] != (secretReference{Name: "app-credentials", Key: "APP_PASSWORD"}) {
		t.Fatal("unexpected convention resolution")
	}
}

func TestKubernetesSecretProfileDirectorySymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "profile")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "current")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(root, "compose.yaml")
	writeFile(t, compose, "services:\n  app:\n    environment: {PASSWORD: value}\n")
	resolve := func(path string) string {
		t.Helper()
		o := resolveKubernetesSettings(alias, kubernetesSettings{}, kubernetesSettings{}, KubernetesOptions{})
		if err := resolveComposeSecrets(compose, alias, nil, map[string]secretFileReference{"PASSWORD": {File: path}}, &o); err != nil {
			t.Fatal(err)
		}
		return o.SecretFiles["app-credentials"]["PASSWORD"]
	}
	if _, err := readSecretFile(resolve("secret"), "."); err != nil {
		t.Fatal("relative secret under symlinked profile should be readable")
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"link", filepath.Join(alias, "secret")} {
		if _, err := readSecretFile(resolve(path), "."); err == nil {
			t.Fatal("secret path symlink accepted")
		}
	}
}

func TestComposeSecretConsumerResolution(t *testing.T) {
	for _, tc := range []struct {
		name, compose string
		ok            bool
	}{
		{"mapping", "services:\n  app:\n    environment: {PASSWORD: '${DIFFERENT}'}\n", true},
		{"list", "services:\n  app:\n    environment: ['PASSWORD=${OTHER}']\n", true},
		{"anchor", "x-env: &env {PASSWORD: '${OTHER}'}\nservices:\n  app:\n    environment: *env\n", true},
		{"missing", "services:\n  app:\n    environment: {OTHER: value}\n", false},
		{"ambiguous", "services:\n  app:\n    environment: {PASSWORD: x}\n  worker:\n    environment: {PASSWORD: y}\n", false},
		{"duplicate-list", "services:\n  app:\n    environment: [PASSWORD=x, PASSWORD=y]\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "compose.yaml")
			writeFile(t, path, tc.compose)
			dir := t.TempDir()
			o := resolveKubernetesSettings(dir, kubernetesSettings{}, kubernetesSettings{}, KubernetesOptions{})
			err := resolveComposeSecrets(path, dir, nil, map[string]secretFileReference{"PASSWORD": {File: "secret"}}, &o)
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected resolution: %v", err)
			}
			if tc.ok && o.SecretEnvironment["app"]["PASSWORD"].Name != "app-credentials" {
				t.Fatal("wrong consumer or Secret name")
			}
		})
	}
}

func TestComposeSecretInputResolution(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yaml")
	writeFile(t, compose, `services:
  database:
    environment:
      POSTGRES_PASSWORD: ${DB_PASSWORD}
  app:
    environment:
      - DB_POSTGRESDB_PASSWORD=${DB_PASSWORD:?required}
      - OTHER=${OTHER:-default}
`)
	o := resolveKubernetesSettings(dir, kubernetesSettings{}, kubernetesSettings{}, KubernetesOptions{})
	if err := resolveComposeSecrets(compose, dir, nil, map[string]secretFileReference{
		"DB_PASSWORD": {File: "secrets/db"},
	}, &o); err != nil {
		t.Fatal(err)
	}
	for service, key := range map[string]string{"database": "POSTGRES_PASSWORD", "app": "DB_POSTGRESDB_PASSWORD"} {
		name := service + "-credentials"
		if o.SecretFiles[name][key] != filepath.Join(dir, "secrets/db") ||
			o.SecretEnvironment[service][key] != (secretReference{Name: name, Key: key}) {
			t.Fatalf("incorrect mapping for %s/%s", service, key)
		}
	}
}

func TestComposeSecretInputRejectsCompositeExpressions(t *testing.T) {
	for _, expression := range []string{
		`prefix-${TOKEN:-fallback}`,
		`prefix-${OTHER:-${TOKEN}}`,
	} {
		t.Run(expression, func(t *testing.T) {
			dir := t.TempDir()
			compose := filepath.Join(dir, "compose.yaml")
			writeFile(t, compose, `services:
  app:
    environment:
      TOKEN_VALUE: ${TOKEN}
      URL: "`+expression+`"
`)
			o := resolveKubernetesSettings(dir, kubernetesSettings{}, kubernetesSettings{}, KubernetesOptions{})
			if err := resolveComposeSecrets(compose, dir, nil, map[string]secretFileReference{
				"TOKEN": {File: "secret"},
			}, &o); err == nil {
				t.Fatal("composite secret expression should not be mapped as a literal secret")
			}
			if len(o.SecretFiles) != 0 || len(o.SecretEnvironment) != 0 {
				t.Fatal("composite reference partially mapped the file secret")
			}
		})
	}
}

func TestSecretConventionRealConverter(t *testing.T) {
	c, f, o := kubeFixture(t)
	writeFile(t, filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), `name: demo
services:
  app:
    image: example.invalid/demo:1
    environment:
      APP_PASSWORD: ${UNSET_SECRET:?must-not-interpolate}
`)
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte("synthetic-convention-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := kubernetesSettings{Secrets: map[string]secretFileReference{
		"UNSET_SECRET": {File: path},
	}}
	o = resolveKubernetesSettings(c.Root, kubernetesSettings{}, settings, o)
	if err := resolveComposeSecrets(filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml"), c.Root, nil, settings.Secrets, &o); err != nil {
		t.Fatal(err)
	}
	c.convert = nil
	commands := f
	if err := c.KubernetesService(context.Background(), commands, "up", "tools/demo", o); err != nil {
		t.Fatal(err)
	}
	if f.objects["v1/Secret/demo/app-credentials"] == nil {
		t.Fatal("convention Secret was not created")
	}
	workload := f.objects["apps/v1/Deployment/demo/app"]
	refs := workloadSecretRefs(workload)
	if len(refs) != 1 || refs[0] != [2]string{"app-credentials", "APP_PASSWORD"} {
		t.Fatalf("unexpected Secret references: %v", refs)
	}
}

func TestCompositeEnvironmentReplacedByWholeSecret(t *testing.T) {
	c, f, o := kubeFixture(t)
	compose := filepath.Join(c.DockerStacks, "tools", "demo", "demo.yaml")
	writeFile(t, compose, `name: demo
services:
  app:
    image: example.invalid/demo:1
    environment:
      DATABASE_URL: "postgres://${USER:?must-not-interpolate}:${PASSWORD:?must-not-interpolate}@db/test"
`)
	path := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(path, []byte("synthetic-database-url"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := kubernetesSettings{Secrets: map[string]secretFileReference{
		"DATABASE_URL": {File: path},
	}}
	o = resolveKubernetesSettings(c.Root, kubernetesSettings{}, settings, o)
	if err := resolveComposeSecrets(compose, c.Root, nil, settings.Secrets, &o); err != nil {
		t.Fatal(err)
	}
	c.convert = nil
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err != nil {
		t.Fatal(err)
	}
	refs := workloadSecretRefs(f.objects["apps/v1/Deployment/demo/app"])
	if len(refs) != 1 || refs[0] != [2]string{"app-credentials", "DATABASE_URL"} {
		t.Fatalf("unexpected Secret references: %v", refs)
	}
}
