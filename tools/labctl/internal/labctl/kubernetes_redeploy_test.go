package labctl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedeployPreviewAndConfirmedReplacement(t *testing.T) {
	c, f, options := kubeFixture(t)
	var output bytes.Buffer
	c.Out = &output
	const sharedNFS = `---
apiVersion: v1
kind: PersistentVolume
metadata:
  name: nfs-pv
spec:
  persistentVolumeReclaimPolicy: Retain
  nfs: {server: example.invalid, path: /shared}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: shared-nfs
  namespace: tools-demo
spec:
  volumeName: nfs-pv
`
	f.generated = generatedFixture + sharedNFS
	invokeKube(t, c, f, options, "up")
	backend := &kubernetesBackend{options: options, stateFile: filepath.Join(options.StateDir, "receipts", "tools", "demo.json")}
	if err := backend.loadReceipt("down", "tools/demo", f.cluster); err != nil {
		t.Fatal(err)
	}
	secret := resourceRecord{APIVersion: "v1", Kind: "Secret", Namespace: "tools-demo", Name: "credentials", UID: "secret-uid"}
	backend.receipt.Resources = append(backend.receipt.Resources, secret)
	if err := backend.save(); err != nil {
		t.Fatal(err)
	}
	f.objects[secret.key()] = kubeObject{"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": secret.Name, "namespace": secret.Namespace, "uid": secret.UID,
			"resourceVersion": "secret-rv",
			"labels":          map[string]any{ownerLabel: backend.receipt.Owner, managerLabel: fieldManager},
			"annotations": map[string]any{stackAnnotation: "tools/demo",
				secretRevisionAnnotation: "00000000000000000000000000000001"}},
		"data": map[string]any{"unconfigured": "dmFsdWU="}}
	nfsPV := resourceRecord{APIVersion: "v1", Kind: "PersistentVolume", Name: "nfs-pv"}
	nfsClaim := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "tools-demo", Name: "shared-nfs"}
	nfsPVUID := text(f.objects[nfsPV.key()].metadata(), "uid")
	nfsClaimUID := text(f.objects[nfsClaim.key()].metadata(), "uid")
	old := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "tools-demo", Name: "data"}
	claim := f.objects[old.key()]
	claim["spec"] = map[string]any{"volumeName": "old-pv", "storageClassName": "local-path"}
	f.objects[(resourceRecord{APIVersion: "v1", Kind: "PersistentVolume", Name: "old-pv"}).key()] = kubeObject{
		"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]any{"name": "old-pv", "uid": "pv-uid",
			"annotations": map[string]any{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
		"spec": map[string]any{"storageClassName": "local-path", "persistentVolumeReclaimPolicy": "Delete",
			"hostPath": map[string]any{"path": "/synthetic"},
			"claimRef": map[string]any{"name": "data", "namespace": "tools-demo", "uid": text(claim.metadata(), "uid")}},
	}
	f.generated = strings.Replace(generatedFixture+sharedNFS, "  name: data\n", "  name: replacement\n", 1)
	f.generated = strings.Replace(f.generated, "  replicas: 1\n", "  replicas: 1\n  template:\n    spec:\n      volumes: []\n", 1)
	before := len(f.calls)
	output.Reset()
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Delete v1/PersistentVolumeClaim/tools-demo/data") ||
		!strings.Contains(output.String(), "Create v1/PersistentVolumeClaim/tools-demo/replacement") ||
		!strings.Contains(output.String(), "Retain v1/PersistentVolumeClaim/tools-demo/shared-nfs") ||
		!strings.Contains(output.String(), "Preview only") {
		t.Fatalf("preview did not identify obsolete claim: %s", output.String())
	}
	for _, call := range f.calls[before:] {
		if call.args[5] == "delete" || call.args[5] == "create" || call.args[5] == "apply" || call.args[5] == "patch" {
			t.Fatal("preview mutated Kubernetes resources")
		}
	}
	// Delete the Deployment and obsolete PVC, then fail before the next
	// resource. Retry must use the durable journal, not re-adopt the PVC.
	pv := f.objects[(resourceRecord{APIVersion: "v1", Kind: "PersistentVolume", Name: "old-pv"}).key()]
	f.afterDelete = func(object kubeObject) {
		if reference(object).workload() {
			pv["spec"].(map[string]any)["persistentVolumeReclaimPolicy"] = "Retain"
			f.afterDelete = nil
		}
	}
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, true); err == nil {
		t.Fatal("PV change before deletion was not rejected")
	}
	if f.objects[old.key()] == nil {
		t.Fatal("claim was deleted after PV protection changed")
	}
	pv["spec"].(map[string]any)["persistentVolumeReclaimPolicy"] = "Delete"
	f.failDeleteAt = 3
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, true); err == nil {
		t.Fatal("injected deletion failure was not reported")
	}
	if f.objects[old.key()] != nil {
		t.Fatal("test did not interrupt after claim deletion")
	}
	if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", options); err == nil {
		t.Fatal("normal up ignored an incomplete redeploy journal")
	}
	desired := f.generated
	f.generated = strings.Replace(desired, "replicas: 1", "replicas: 2", 1)
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, true); err == nil {
		t.Fatal("changed desired inputs accepted during retry")
	}
	f.generated = desired
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, true); err != nil {
		t.Fatal(err)
	}
	if f.objects[old.key()] != nil {
		t.Fatal("obsolete claim remains")
	}
	newClaim := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "tools-demo", Name: "replacement"}
	if f.objects[newClaim.key()] == nil {
		t.Fatal("replacement claim was not created")
	}
	if f.objects[(resourceRecord{APIVersion: "v1", Kind: "Namespace", Name: "tools-demo"}).key()] == nil {
		t.Fatal("namespace was not retained")
	}
	if text(f.objects[nfsPV.key()].metadata(), "uid") != nfsPVUID || text(f.objects[nfsClaim.key()].metadata(), "uid") != nfsClaimUID {
		t.Fatal("NFS volume or claim identity changed")
	}
	retainedSecret := f.objects[secret.key()]
	if text(retainedSecret.metadata(), "uid") != secret.UID || retainedSecret["data"].(map[string]any)["unconfigured"] != "dmFsdWU=" {
		t.Fatal("owned Secret identity or unconfigured key was lost")
	}
	archives, err := filepath.Glob(filepath.Join(options.StateDir, "history", "*.json"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("completed receipt not archived: %v", err)
	}
	if _, err := os.Stat(archives[0]); err != nil {
		t.Fatal(err)
	}
}

func TestRedeployDigestDoesNotIncludeSecretValues(t *testing.T) {
	secret := kubeObject{"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": "example", "namespace": "demo"},
		"data":     map[string]any{"password": "first"}}
	first, err := redeployDesiredDigest([]kubeObject{secret})
	if err != nil {
		t.Fatal(err)
	}
	secret["data"] = map[string]any{"password": "second"}
	second, err := redeployDesiredDigest([]kubeObject{secret})
	if err != nil || first != second {
		t.Fatal("Secret values affected the stored digest")
	}
	secret["data"] = map[string]any{"password": "second", "additional": "dmFsdWU="}
	withKey, err := redeployDesiredDigest([]kubeObject{secret})
	if err != nil || withKey == second {
		t.Fatal("changed Secret key names were not detected")
	}
	secret.metadata()["name"] = "different"
	third, err := redeployDesiredDigest([]kubeObject{secret})
	if err != nil || first == third {
		t.Fatal("changed desired identity was not detected")
	}
}

func TestRedeployRejectsSecretRetirementBeforeTargetAccess(t *testing.T) {
	c, f, options := kubeFixture(t)
	options.RetireSecretKeys = map[string][]string{"credentials": {"old"}}
	if err := c.KubernetesRedeploy(context.Background(), f, "tools/demo", options, true); err == nil {
		t.Fatal("redeploy combined with Secret key retirement")
	}
	if len(f.calls) != 0 {
		t.Fatal("target accessed before rejecting Secret retirement")
	}
}

func TestRedeployRejectsUnsafeClaimBindings(t *testing.T) {
	for _, mode := range []string{"nfs", "csi", "foreign", "bad-claimref", "retain", "unknown-provisioner", "owned-pv"} {
		t.Run(mode, func(t *testing.T) {
			r := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "old", UID: "claim-uid"}
			claim := kubeObject{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
				"metadata": map[string]any{"name": r.Name, "namespace": r.Namespace, "uid": r.UID,
					"labels":      map[string]any{ownerLabel: "owner", managerLabel: fieldManager},
					"annotations": map[string]any{stackAnnotation: "tools/demo"}},
				"spec": map[string]any{"storageClassName": "local-path", "volumeName": "pv"}}
			pv := kubeObject{"apiVersion": "v1", "kind": "PersistentVolume",
				"metadata": map[string]any{"name": "pv", "uid": "pv-uid",
					"annotations": map[string]any{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
				"spec": map[string]any{"storageClassName": "local-path", "persistentVolumeReclaimPolicy": "Delete",
					"hostPath": map[string]any{"path": "/synthetic"},
					"claimRef": map[string]any{"name": r.Name, "namespace": r.Namespace, "uid": r.UID}}}
			spec := pv["spec"].(map[string]any)
			b := &kubernetesBackend{controller: &Controller{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}},
				receipt: stackReceipt{Stack: "tools/demo", Owner: "owner"}}
			switch mode {
			case "nfs":
				spec["nfs"] = map[string]any{}
			case "csi":
				spec["csi"] = map[string]any{}
			case "foreign":
				claim.metadata()["labels"] = map[string]any{}
			case "bad-claimref":
				spec["claimRef"].(map[string]any)["uid"] = "other"
			case "retain":
				spec["persistentVolumeReclaimPolicy"] = "Retain"
			case "unknown-provisioner":
				pv.metadata()["annotations"] = map[string]any{}
			case "owned-pv":
				b.receipt.Resources = []resourceRecord{{APIVersion: "v1", Kind: "PersistentVolume", Name: "pv", UID: "pv-uid"}}
			}
			f := &uninstallCommands{objects: map[string]kubeObject{reference(pv).key(): pv}}
			b.commands = f
			if err := b.validateRedeployClaim(context.Background(), r, claim); err == nil {
				t.Fatal("unsafe storage was accepted")
			}
		})
	}
}

func TestRedeployRejectsDesiredReferenceToObsoleteClaim(t *testing.T) {
	old := resourceRecord{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: "demo", Name: "old", UID: "uid"}
	b := &kubernetesBackend{receipt: stackReceipt{Resources: []resourceRecord{old}}}
	desired := []kubeObject{{"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "app", "namespace": "demo"},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"volumes": []any{
			map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "old"}},
		}}}}}}
	if _, err := b.redeploySelection(context.Background(), desired, strings.Repeat("a", 64)); err == nil {
		t.Fatal("desired workload references a claim selected for deletion")
	}
}
