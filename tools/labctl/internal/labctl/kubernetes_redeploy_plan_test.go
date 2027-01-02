package labctl

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedeployPlanSelectsOnlyObsoleteClaims(t *testing.T) {
	ns := resourceRecord{APIVersion: "v1", Kind: "Namespace", Name: "demo", UID: "ns"}
	app := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "app"}
	old := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "old", UID: "old"}
	shared := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "shared", UID: "shared"}
	pv := resourceRecord{APIVersion: "v1", Kind: "PersistentVolume", Name: "nfs", UID: "pv"}
	secret := resourceRecord{APIVersion: "v1", Kind: "Secret", Namespace: "demo", Name: "credentials", UID: "secret"}
	object := func(r resourceRecord) kubeObject {
		return kubeObject{"apiVersion": r.APIVersion, "kind": r.Kind, "metadata": map[string]any{"name": r.Name, "namespace": r.Namespace}}
	}
	receipt := stackReceipt{Resources: []resourceRecord{ns, app, old, shared, pv, secret}}
	desired := []kubeObject{object(ns), object(app), object(shared), object(pv), object(secret)}
	plan, err := planRedeploy(receipt, desired, map[string]bool{shared.key(): true, old.key(): false})
	if err != nil {
		t.Fatal(err)
	}
	deleted := map[string]bool{}
	for _, r := range plan.Delete {
		deleted[r.key()] = true
	}
	if len(deleted) != 2 || !deleted[app.key()] || !deleted[old.key()] || len(plan.Retain) != 4 {
		t.Fatalf("unexpected selection: %+v", plan)
	}
	if _, err := planRedeploy(receipt, desired, map[string]bool{old.key(): true}); err == nil {
		t.Fatal("obsolete protected claim was selected")
	}
	if _, err := planRedeploy(receipt, desired, nil); err == nil {
		t.Fatal("unclassified claim was accepted")
	}
	if _, err := planRedeploy(receipt, desired[:3], map[string]bool{old.key(): false}); err == nil {
		t.Fatal("removed persistent volume was accepted")
	}
	if _, err := planRedeploy(receipt, desired[:4], map[string]bool{old.key(): false}); err == nil {
		t.Fatal("removed retained Secret was accepted")
	}
	receipt.Resources[2].UID = ""
	if _, err := planRedeploy(receipt, desired, map[string]bool{old.key(): false}); err == nil {
		t.Fatal("claim without a recorded UID was accepted")
	}
}

func TestRedeployJournalSelectionIsImmutable(t *testing.T) {
	dir := t.TempDir()
	workload := resourceRecord{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "demo", Name: "app", UID: "work"}
	old := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "old", UID: "old"}
	kept := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "kept", UID: "kept"}
	secret := resourceRecord{APIVersion: "v1", Kind: "Secret", Namespace: "demo", Name: "secret", UID: "secret"}
	selection := map[string]bool{workload.key(): false, old.key(): false}
	receipt := stackReceipt{Version: 1, Stack: "tools/demo", Cluster: "cluster", Owner: "owner",
		Resources: []resourceRecord{workload, old, kept, secret}, Uninstalling: true,
		Uninstall: &uninstallJournal{DeleteData: true, Redeploy: true, Selected: selection, DesiredDigest: strings.Repeat("a", 64)}}
	if !validUninstallJournal(receipt) {
		t.Fatal("valid selective journal rejected")
	}
	b := &kubernetesBackend{controller: &Controller{Out: io.Discard, Err: io.Discard},
		options: KubernetesOptions{StateDir: dir}, stateFile: filepath.Join(dir, "receipt.json"), receipt: receipt}
	changed := map[string]bool{workload.key(): false, kept.key(): false}
	if err := b.uninstallSelection(context.Background(), true, true, changed, strings.Repeat("a", 64)); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("changed selection accepted: %v", err)
	}
	if err := b.uninstallSelection(context.Background(), true, true, selection, strings.Repeat("b", 64)); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("changed desired digest accepted: %v", err)
	}
	if err := b.uninstall(context.Background(), true, true); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("redeploy journal accepted by normal uninstall: %v", err)
	}
	selection[secret.key()] = false
	if validUninstallJournal(receipt) {
		t.Fatal("journal selecting a Secret for deletion was accepted")
	}
	delete(selection, secret.key())
	delete(selection, workload.key())
	if validUninstallJournal(receipt) {
		t.Fatal("journal without a workload deletion was accepted")
	}
}
