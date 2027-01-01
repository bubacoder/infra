package labctl

import (
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReinstallRejectsMissingRetainedStorage(t *testing.T) {
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "uid"}
	retained := map[string]resourceRecord{pvc.key(): pvc}
	if err := validateRetainedResources(nil, retained); err == nil {
		t.Fatal("omitted retained PVC accepted")
	}
	object := kubeObject{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{"namespace": "demo", "name": "data"}}
	if err := validateRetainedResources([]kubeObject{object}, retained); err != nil {
		t.Fatalf("included retained PVC rejected: %v", err)
	}
}

func archiveFixture(t *testing.T) (*kubernetesBackend, *uninstallCommands, string) {
	t.Helper()
	dir := t.TempDir()
	ns := resourceRecord{APIVersion: "v1", Kind: "Namespace", Name: "demo", UID: "ns"}
	work := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "work"}
	pvc := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "data", UID: "pvc"}
	object := func(r resourceRecord) kubeObject {
		return kubeObject{"apiVersion": r.APIVersion, "kind": r.Kind, "metadata": map[string]any{
			"name": r.Name, "namespace": r.Namespace, "uid": r.UID, "resourceVersion": "1",
			"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo"},
		}}
	}
	f := &uninstallCommands{objects: map[string]kubeObject{ns.key(): object(ns), work.key(): object(work), pvc.key(): object(pvc)}}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard}, commands: f,
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"),
		receipt: stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner", Resources: []resourceRecord{ns, work, pvc}}}
	return b, f, dir
}

func TestReleaseRetainedClaimKeepsLiveData(t *testing.T) {
	b, f, _ := archiveFixture(t)
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	if err := b.prepareReinstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.options.ReleaseClaims = []string{"demo/data"}
	if err := b.releaseRetainedClaims(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, retained := b.retained["v1/PersistentVolumeClaim/demo/data"]; retained {
		t.Fatal("released claim remains in the ownership set")
	}
	if f.objects["v1/PersistentVolumeClaim/demo/data"] == nil {
		t.Fatal("released claim or its data was deleted")
	}
}

func TestReleaseRetainedClaimRejectsUnsafeSelections(t *testing.T) {
	pvc := kubeObject{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{"namespace": "demo", "name": "data"}}
	for name, test := range map[string]struct {
		value   string
		objects []kubeObject
	}{
		"generated": {value: "demo/data", objects: []kubeObject{pvc}},
		"unknown":   {value: "demo/missing"},
		"malformed": {value: "not-a-claim"},
	} {
		t.Run(name, func(t *testing.T) {
			b, _, _ := archiveFixture(t)
			if err := b.uninstall(context.Background(), true, false); err != nil {
				t.Fatal(err)
			}
			if err := b.prepareReinstall(context.Background()); err != nil {
				t.Fatal(err)
			}
			b.options.ReleaseClaims = []string{test.value}
			if err := b.releaseRetainedClaims(context.Background(), test.objects); err == nil {
				t.Fatal("unsafe claim release accepted")
			}
		})
	}
}

func TestCompletedReceiptArchiveAndReinstall(t *testing.T) {
	b, _, dir := archiveFixture(t)
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	old := b.receipt
	archive := filepath.Join(dir, "history", hex.EncodeToString([]byte(old.Stack))+"-"+old.Uninstall.ArchiveID+".json")
	activeInfo, _ := os.Stat(b.stateFile)
	archiveInfo, err := os.Stat(archive)
	if err != nil || !os.SameFile(activeInfo, archiveInfo) {
		t.Fatal("completed receipt was not durably linked to history")
	}
	original, _ := os.ReadFile(archive)
	if err := b.prepareReinstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !b.fresh || !b.reinstall || b.receipt.Owner != old.Owner || len(b.retained) != 2 {
		t.Fatal("reinstall lost retained identities")
	}
	b.receipt.Resources = old.Resources
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(archive)
	if string(after) != string(original) {
		t.Fatal("reinstall modified archive")
	}
	activeInfo, _ = os.Stat(b.stateFile)
	if os.SameFile(activeInfo, archiveInfo) {
		t.Fatal("active receipt still aliases history after save")
	}
}

func TestReinstallRequiresArchiveAndRetainedIdentity(t *testing.T) {
	b, f, dir := archiveFixture(t)
	if err := b.uninstall(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "history", hex.EncodeToString([]byte(b.receipt.Stack))+"-"+b.receipt.Uninstall.ArchiveID+".json")
	archive, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := b.prepareReinstall(context.Background()); err == nil {
		t.Fatal("reinstall accepted missing archive")
	}
	// A byte-identical copy is not evidence that the active receipt was archived.
	if err := os.WriteFile(path, archive, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.prepareReinstall(context.Background()); err == nil {
		t.Fatal("reinstall accepted a separately created duplicate")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := b.archiveCompletedReceipt(); err != nil {
		t.Fatal(err)
	}
	ns := b.receipt.Resources[0]
	f.objects[ns.key()].metadata()["uid"] = "replacement"
	if err := b.prepareReinstall(context.Background()); err == nil || !strings.Contains(err.Error(), "UID changed") {
		t.Fatalf("replaced namespace accepted: %v", err)
	}
}

func TestArchiveCollisionPreservesActiveReceipt(t *testing.T) {
	b, _, dir := archiveFixture(t)
	b.receipt.Uninstalling = true
	b.receipt.Uninstall = &uninstallJournal{Selected: map[string]bool{b.receipt.Resources[1].key(): true},
		Completed: true, ArchiveID: "00112233445566778899aabbccddeeff"}
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "history"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "history", hex.EncodeToString([]byte(b.receipt.Stack))+"-"+b.receipt.Uninstall.ArchiveID+".json")
	if err := os.WriteFile(path, []byte("collision"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.archiveCompletedReceipt(); err == nil {
		t.Fatal("archive collision accepted")
	}
	if data, _ := os.ReadFile(path); string(data) != "collision" {
		t.Fatal("archive collision overwritten")
	}
	if _, err := os.Stat(b.stateFile); err != nil {
		t.Fatal("active recovery receipt lost")
	}
}

func TestKubernetesUpAfterArchivedUninstall(t *testing.T) {
	c, f, options := kubeFixture(t)
	invokeKube(t, c, f, options, "up")
	b := &kubernetesBackend{controller: c, commands: f, options: options, stateFile: filepath.Join(options.StateDir, "receipts", "tools", "demo.json")}
	if err := b.loadReceipt("down", "tools/demo", f.cluster); err != nil {
		t.Fatal(err)
	}
	selected := map[string]bool{}
	for _, r := range b.receipt.Resources {
		if uninstallSelected(r, false) {
			selected[r.key()] = true
			delete(f.objects, r.key())
		}
	}
	b.receipt.Uninstalling = true
	b.receipt.Uninstall = &uninstallJournal{Selected: selected, Completed: true, ArchiveID: "00112233445566778899aabbccddeeff"}
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	if err := b.archiveCompletedReceipt(); err != nil {
		t.Fatal(err)
	}
	invokeKube(t, c, f, options, "up")
	b.receipt = stackReceipt{}
	if err := b.loadReceipt("down", "tools/demo", f.cluster); err != nil {
		t.Fatal(err)
	}
	if b.receipt.Uninstalling || b.receipt.Uninstall != nil {
		t.Fatal("fresh active receipt not established")
	}
	files, err := filepath.Glob(filepath.Join(options.StateDir, "history", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archive not preserved: %v %v", files, err)
	}
}
