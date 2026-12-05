package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type uninstallCommands struct {
	objects     map[string]kubeObject
	bodies      []map[string]any
	paths       []string
	pending     bool
	consumers   []kubeObject
	consumerErr bool
}

func TestUninstallRejectsOverlongHistoryNameBeforeMutation(t *testing.T) {
	dir := t.TempDir()
	stack := strings.Repeat("a", 54) + "/" + strings.Repeat("b", 54)
	f := &uninstallCommands{}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir},
		receipt: stackReceipt{Version: 1, Stack: stack, Cluster: "cluster", Owner: "owner"}}
	if err := b.uninstall(context.Background(), true, false); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("overlong archive name accepted: %v", err)
	}
	if b.receipt.Uninstall != nil || len(f.paths) != 0 {
		t.Fatal("uninstall mutated state before archive name validation")
	}
}

func (f *uninstallCommands) Run(_ context.Context, _ string, in Invocation) error {
	args := in.Args[5:]
	switch args[0] {
	case "get":
		if strings.HasPrefix(args[1], "pods,") {
			if f.consumerErr {
				return io.ErrUnexpectedEOF
			}
			items := f.consumers
			if items == nil {
				items = []kubeObject{}
			}
			return json.NewEncoder(in.Stdout).Encode(map[string]any{"kind": "List", "items": items})
		}
		for _, object := range f.objects {
			r := reference(object)
			if r.resource() == args[1] && r.Name == args[2] {
				return json.NewEncoder(in.Stdout).Encode(object)
			}
		}
	case "delete":
		var body map[string]any
		if err := json.NewDecoder(in.Stdin).Decode(&body); err != nil {
			return err
		}
		f.bodies = append(f.bodies, body)
		f.paths = append(f.paths, args[2])
		if !f.pending {
			for key, object := range f.objects {
				r := reference(object)
				if strings.HasSuffix(args[2], "/"+r.Name) && (strings.Contains(args[2], "/deployments/") == r.workload()) {
					delete(f.objects, key)
				}
			}
		}
	}
	return nil
}

func TestUninstallJournalAndPendingWorkload(t *testing.T) {
	dir := t.TempDir()
	workload := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "work"}
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "pvc"}
	obj := func(r resourceRecord) kubeObject {
		return kubeObject{"apiVersion": r.APIVersion, "kind": r.Kind, "metadata": map[string]any{
			"name": r.Name, "namespace": r.Namespace, "uid": r.UID, "resourceVersion": "1",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"},
		}}
	}
	f := &uninstallCommands{objects: map[string]kubeObject{workload.key(): obj(workload), pvc.key(): obj(pvc)}, pending: true}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{workload, pvc}}}
	if err := b.uninstall(context.Background(), true, false); err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("expected pending workload: %v", err)
	}
	if len(f.paths) != 1 || !b.receipt.Uninstall.Selected[workload.key()] {
		t.Fatal("PVC was touched or journal intent is incorrect")
	}
	var persisted stackReceipt
	data, _ := os.ReadFile(b.stateFile)
	if err := strictCatalogJSON(data, &persisted); err != nil || !persisted.Uninstall.Selected[workload.key()] {
		t.Fatalf("missing durable intent: %v", err)
	}
	if err := b.uninstall(context.Background(), true, true); err == nil {
		t.Fatal("allowed data selection change")
	}
	delete(f.objects, workload.key())
	f.pending = false
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	if len(f.paths) != 1 {
		t.Fatalf("retained PVC was deleted: %v", f.paths)
	}
}

func TestUninstallPVCOptInFailsClosedBeforeMutation(t *testing.T) {
	dir := t.TempDir()
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "pvc"}
	f := &uninstallCommands{consumerErr: true, objects: map[string]kubeObject{pvc.key(): {"apiVersion": pvc.APIVersion, "kind": pvc.Kind,
		"metadata": map[string]any{"name": pvc.Name, "namespace": pvc.Namespace, "uid": pvc.UID, "resourceVersion": "1",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"}}}}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{pvc}}}
	if err := b.uninstall(context.Background(), true, true); err == nil || !strings.Contains(err.Error(), "cannot inspect PVC consumers") {
		t.Fatalf("unsafe PVC deletion allowed: %v", err)
	}
	if len(f.paths) != 0 || b.receipt.Uninstall != nil {
		t.Fatal("mutated before PVC safety check")
	}
}

func TestPVCConsumerOwnershipAndPostDelete(t *testing.T) {
	deploy := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "dep"}
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "pvc"}
	owner := func(kind, name, uid string) []any {
		return []any{map[string]any{"apiVersion": "apps/v1", "kind": kind, "name": name, "uid": uid, "controller": true}}
	}
	rs := kubeObject{"apiVersion": "apps/v1", "kind": "ReplicaSet", "metadata": map[string]any{
		"name": "rs", "namespace": "demo", "uid": "rsuid", "ownerReferences": owner("Deployment", "app", "dep")}, "spec": map[string]any{"template": map[string]any{"spec": map[string]any{}}}}
	pod := kubeObject{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{
		"name": "pod", "namespace": "demo", "uid": "poduid", "ownerReferences": owner("ReplicaSet", "rs", "rsuid")},
		"spec": map[string]any{"volumes": []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "data"}}}}}
	f := &uninstallCommands{consumers: []kubeObject{rs, pod}}
	b := &kubernetesBackend{controller: &Controller{Err: io.Discard}, commands: f,
		receipt: stackReceipt{Stack: "tools/demo", Owner: "owner", Resources: []resourceRecord{deploy, pvc}}}
	if err := b.checkPVCConsumers(context.Background(), false, nil); err != nil {
		t.Fatalf("owned chain rejected: %v", err)
	}
	if err := b.checkPVCConsumers(context.Background(), true, nil); err == nil {
		t.Fatal("remaining Pod accepted after workload deletion")
	}
	pod.metadata()["ownerReferences"] = owner("ReplicaSet", "rs", "foreign")
	if err := b.checkPVCConsumers(context.Background(), false, nil); err == nil {
		t.Fatal("foreign owner accepted")
	}
	pod.metadata()["ownerReferences"] = owner("ReplicaSet", "rs", "rsuid")
	pod["spec"] = map[string]any{}
	if err := b.checkPVCConsumers(context.Background(), true, nil); err == nil {
		t.Fatal("dependent Pod without PVC reference accepted")
	}
}

func TestPVCReferencesOnlyPodVolumeFields(t *testing.T) {
	object := kubeObject{"kind": "Deployment", "spec": map[string]any{
		"template": map[string]any{"spec": map[string]any{
			"nodeSelector": map[string]any{"volumes": "enabled"},
		}},
	}}
	if found, err := pvcReferences(object, map[string]bool{"data": true}); err != nil || found {
		t.Fatalf("unrelated field treated as volume: found=%v err=%v", found, err)
	}
	podSpec := object["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	podSpec["volumes"] = "invalid"
	if _, err := pvcReferences(object, map[string]bool{"data": true}); err == nil {
		t.Fatal("malformed pod volumes accepted")
	}
}

func TestPVCConsumerScanExcludesAbsentClaims(t *testing.T) {
	old := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "old", UID: "old-uid"}
	pending := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "pending", UID: "pending-uid"}
	pod := kubeObject{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "other", "namespace": "demo", "uid": "pod"},
		"spec": map[string]any{"volumes": []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "old"}}}}}
	f := &uninstallCommands{consumers: []kubeObject{pod}}
	b := &kubernetesBackend{controller: &Controller{Err: io.Discard}, commands: f,
		receipt: stackReceipt{Resources: []resourceRecord{old, pending}}}
	live := map[string]kubeObject{pending.key(): {}}
	if err := b.checkPVCConsumers(context.Background(), false, live); err != nil {
		t.Fatalf("already absent claim blocked retry: %v", err)
	}
	pod["spec"].(map[string]any)["volumes"] = []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "pending"}}}
	if err := b.checkPVCConsumers(context.Background(), false, live); err == nil {
		t.Fatal("foreign consumer of pending claim accepted")
	}
}

func TestUninstallDeletesPVCWhenConsumersAbsent(t *testing.T) {
	dir := t.TempDir()
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "pvc"}
	f := &uninstallCommands{objects: map[string]kubeObject{pvc.key(): {"apiVersion": pvc.APIVersion, "kind": pvc.Kind,
		"metadata": map[string]any{"name": pvc.Name, "namespace": pvc.Namespace, "uid": pvc.UID, "resourceVersion": "1",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"}}}}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{pvc}}}
	if err := b.uninstall(context.Background(), true, true); err != nil {
		t.Fatal(err)
	}
	if len(f.paths) != 1 || !strings.Contains(f.paths[0], "persistentvolumeclaims") {
		t.Fatalf("PVC not deleted: %v", f.paths)
	}
}

func TestUninstallRetainedIdentityCheckedBeforeMutation(t *testing.T) {
	dir := t.TempDir()
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "original"}
	f := &uninstallCommands{objects: map[string]kubeObject{pvc.key(): {"apiVersion": pvc.APIVersion, "kind": pvc.Kind,
		"metadata": map[string]any{"name": pvc.Name, "namespace": pvc.Namespace, "uid": "replacement", "resourceVersion": "1"}}}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{pvc}}}
	if err := b.uninstall(context.Background(), true, false); err == nil || !strings.Contains(err.Error(), "UID changed") {
		t.Fatalf("retained identity mismatch accepted: %v", err)
	}
	if len(f.paths) != 0 || b.receipt.Uninstall != nil {
		t.Fatal("mutation occurred before retained identity check")
	}
}

func TestUninstallDoesNotCompleteWhileResourceRemains(t *testing.T) {
	dir := t.TempDir()
	r := resourceRecord{APIVersion: "v1", Kind: "Service", Namespace: "demo", Name: "app", UID: "uid"}
	f := &uninstallCommands{pending: true, objects: map[string]kubeObject{r.key(): {"apiVersion": r.APIVersion, "kind": r.Kind,
		"metadata": map[string]any{"name": r.Name, "namespace": r.Namespace, "uid": r.UID, "resourceVersion": "1",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"}}}}}
	var output bytes.Buffer
	b := &kubernetesBackend{controller: &Controller{Out: &output, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{r}}}
	if err := b.uninstall(context.Background(), true, false); err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("pending delete accepted: %v", err)
	}
	if strings.Contains(output.String(), "Uninstalled") {
		t.Fatal("reported completion while resource exists")
	}
}

func TestUninstallRejectsUnjournaledAbsenceAndWithdrawsEmptyCatalog(t *testing.T) {
	dir := t.TempDir()
	r := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "uid"}
	f := &uninstallCommands{objects: map[string]kubeObject{}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{r}}}
	if err := b.uninstall(context.Background(), true, false); err == nil || !strings.Contains(err.Error(), "without durable") {
		t.Fatalf("unexpected absence accepted: %v", err)
	}
	f.objects[r.key()] = kubeObject{"apiVersion": r.APIVersion, "kind": r.Kind, "metadata": map[string]any{
		"name": r.Name, "namespace": r.Namespace, "uid": r.UID, "resourceVersion": "1",
		"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
		"annotations": map[string]any{stackAnnotation: "tools/demo"},
	}}
	record, _ := json.Marshal(b.catalogRecord([]catalogEntry{}))
	if err := os.WriteFile(b.catalogPath(), record, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.catalogPath()); !os.IsNotExist(err) {
		t.Fatal("empty catalog was not withdrawn")
	}
	names, _ := filepath.Glob(filepath.Join(dir, "catalog-history", "withdrawn-*"))
	if len(names) != 1 {
		t.Fatalf("catalog recovery evidence missing: %v", names)
	}
	saved, _ := os.ReadFile(names[0])
	if !bytes.Equal(saved, record) {
		t.Fatal("withdrawn catalog changed")
	}
}

func TestUninstallRejectsNonemptyCatalog(t *testing.T) {
	dir := t.TempDir()
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard},
		options: KubernetesOptions{StateDir: dir},
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner"}}
	if _, err := b.checkCatalogDestination(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(b.catalogRecord([]catalogEntry{{}}))
	if err := os.WriteFile(b.catalogPath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.uninstall(context.Background(), true, false); err == nil {
		t.Fatal("nonempty catalog accepted")
	}
	if b.receipt.Uninstall != nil {
		t.Fatal("journal created before catalog validation")
	}
	if _, err := os.Stat(b.catalogPath()); err != nil {
		t.Fatal("catalog was removed")
	}
}

func TestUninstallPreviewAndGuardedDelete(t *testing.T) {
	dir := t.TempDir()
	r := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "uid1"}
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "uid2"}
	object := func(r resourceRecord) kubeObject {
		return kubeObject{"apiVersion": r.APIVersion, "kind": r.Kind, "metadata": map[string]any{
			"name": r.Name, "namespace": r.Namespace, "uid": r.UID, "resourceVersion": "42",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"},
		}}
	}
	f := &uninstallCommands{objects: map[string]kubeObject{r.key(): object(r), pvc.key(): object(pvc)}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{r, pvc}}}
	if err := b.uninstall(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	if len(f.bodies) != 0 || b.receipt.Uninstalling {
		t.Fatal("preview mutated state")
	}
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	if len(f.bodies) != 1 || f.paths[0] != "/apis/apps/v1/namespaces/demo/deployments/app" {
		t.Fatalf("unexpected deletes: %v", f.paths)
	}
	p := f.bodies[0]["preconditions"].(map[string]any)
	if p["uid"] != "uid1" || p["resourceVersion"] != "42" {
		t.Fatalf("missing delete preconditions: %v", p)
	}
	if f.bodies[0]["propagationPolicy"] != "Foreground" {
		t.Fatal("workload deletion must use foreground propagation")
	}
	data, err := os.ReadFile(b.stateFile)
	if err != nil || !bytes.Contains(data, []byte(`"uninstalling": true`)) {
		t.Fatalf("receipt not retained: %v", err)
	}
	if err := strictCatalogJSON(data, &stackReceipt{}); err != nil {
		t.Fatal(err)
	}
}

func TestUninstallRejectsForeignAndUnsafeCatalog(t *testing.T) {
	dir := t.TempDir()
	r := resourceRecord{APIVersion: "v1", Kind: "Secret", Namespace: "demo", Name: "secret", UID: "expected"}
	f := &uninstallCommands{objects: map[string]kubeObject{r.key(): {"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "secret", "namespace": "demo", "uid": "other", "resourceVersion": "1"}}}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{r}}}
	if err := b.uninstall(context.Background(), true, true); err == nil || !strings.Contains(err.Error(), "UID changed") {
		t.Fatalf("expected UID refusal, got %v", err)
	}
	if len(f.bodies) != 0 || b.receipt.Uninstalling {
		t.Fatal("mutated before validation")
	}
	if err := os.WriteFile(b.catalogPath(), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.objects[r.key()] = kubeObject{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{
		"name": "secret", "namespace": "demo", "uid": "expected", "resourceVersion": "1",
		"annotations": map[string]any{stackAnnotation: "tools/demo"},
	}}
	if err := b.uninstall(context.Background(), true, true); err == nil || !strings.Contains(err.Error(), "catalog") || b.receipt.Uninstalling || len(f.bodies) != 0 {
		t.Fatalf("unsafe catalog was not rejected before deletion: %v", err)
	}
}
