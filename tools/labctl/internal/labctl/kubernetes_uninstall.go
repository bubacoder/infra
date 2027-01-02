package labctl

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// KubernetesUninstall previews or removes receipt-owned resources. The receipt
// remains active until a later reinstall replaces it after archive verification.
func (c *Controller) KubernetesUninstall(ctx context.Context, commands Commands, stack string, options KubernetesOptions, confirm, deleteData bool) error {
	category, service, err := splitStack(stack)
	if err != nil {
		return err
	}
	stack = filepath.ToSlash(filepath.Join(category, service))
	if options.Context == "" || options.Kubeconfig == "" || options.StateDir == "" {
		return errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
	}
	b := &kubernetesBackend{controller: c, commands: commands, options: options}
	lock, err := b.lockStack(stack)
	if err != nil {
		return err
	}
	defer os.Remove(lock)
	snapshot, err := b.pinTarget(ctx)
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)
	var cluster bytes.Buffer
	if err := b.kubectl(ctx, &cluster, "get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"); err != nil {
		return err
	}
	if strings.TrimSpace(cluster.String()) == "" {
		return errors.New("cluster identity is empty")
	}
	if err := b.loadReceipt("uninstall", stack, cluster.String()); err != nil {
		return err
	}
	return b.uninstall(ctx, confirm, deleteData)
}

func (b *kubernetesBackend) uninstall(ctx context.Context, confirm, deleteData bool) error {
	return b.uninstallSelection(ctx, confirm, deleteData, nil, "")
}

// A non-nil selection is a redeploy plan. Its keys, not their values, select
// resources; intent values are recorded durably immediately before deletion.
func (b *kubernetesBackend) uninstallSelection(ctx context.Context, confirm, deleteData bool, selection map[string]bool, digest string) error {
	if len([]byte(b.receipt.Stack)) > 108 {
		return errors.New("stack name is too long for a safe uninstall archive")
	}
	if !validUninstallJournal(b.receipt) {
		return errors.New("invalid uninstall journal; preserve receipt")
	}
	if b.receipt.Uninstall != nil && b.receipt.Uninstall.DeleteData != deleteData {
		return errors.New("uninstall data selection is immutable; retry with original selection")
	}
	if selection != nil {
		proposed := b.receipt
		proposed.Uninstalling = true
		proposed.Uninstall = &uninstallJournal{DeleteData: deleteData, Redeploy: true, Selected: selection, DesiredDigest: digest}
		if !validUninstallJournal(proposed) {
			return errors.New("invalid redeploy resource selection; preserve receipt")
		}
	}
	if b.receipt.Uninstall != nil {
		journal := b.receipt.Uninstall
		if journal.Redeploy != (selection != nil) || (selection != nil && (!sameSelection(journal.Selected, selection) || journal.DesiredDigest != digest)) {
			return errors.New("uninstall resource selection is immutable; preserve receipt and retry original operation")
		}
	}
	selected := func(r resourceRecord) bool {
		if selection == nil {
			return uninstallSelected(r, deleteData)
		}
		_, ok := selection[r.key()]
		return ok
	}
	live := make(map[string]kubeObject)
	for _, r := range b.receipt.Resources {
		if !selected(r) {
			object, err := b.get(ctx, r)
			if err != nil {
				return err
			}
			if object == nil || r.UID == "" {
				return fmt.Errorf("%s retained identity unavailable; preserve receipt", r.key())
			}
			if err := b.verify(r, object); err != nil {
				return err
			}
			fmt.Fprintf(b.controller.Out, "Retain %s\n", r.key())
			continue
		}
		object, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if object == nil {
			if b.receipt.Uninstall == nil || !b.receipt.Uninstall.Selected[r.key()] {
				return fmt.Errorf("%s is absent without durable delete intent; preserve receipt", r.key())
			}
			fmt.Fprintf(b.controller.Out, "Already absent %s\n", r.key())
			continue
		}
		if r.UID == "" {
			return fmt.Errorf("%s has no recorded UID; preserve receipt and review identity", r.key())
		}
		if err := b.verify(r, object); err != nil {
			return err
		}
		if text(object.metadata(), "resourceVersion") == "" {
			return fmt.Errorf("%s has no resourceVersion", r.key())
		}
		live[r.key()] = object
		fmt.Fprintf(b.controller.Out, "Delete %s\n", r.key())
	}
	if deleteData {
		if err := b.checkPVCConsumers(ctx, false, live); err != nil {
			return err
		}
	}
	if !confirm {
		return nil
	}
	// A previous save may have renamed the receipt but failed to sync its
	// directory. Make loaded intent durable before issuing any deletion.
	if b.receipt.Uninstall != nil {
		if err := syncDirectory(filepath.Dir(b.stateFile)); err != nil {
			return err
		}
	}
	if b.receipt.Uninstall == nil {
		selectedResources := map[string]bool{}
		for _, r := range b.receipt.Resources {
			if selected(r) {
				selectedResources[r.key()] = false
			}
		}
		b.receipt.Uninstalling = true
		b.receipt.Uninstall = &uninstallJournal{DeleteData: deleteData, Selected: selectedResources, Redeploy: selection != nil, DesiredDigest: digest}
		if !validUninstallJournal(b.receipt) {
			return errors.New("invalid uninstall selection; preserve receipt")
		}
		if err := b.save(); err != nil {
			return err
		}
	}
	// Delete workloads before services and storage, regardless of receipt order.
	for _, workloads := range []bool{true, false} {
		for _, r := range b.receipt.Resources {
			object := live[r.key()]
			if object == nil || r.workload() != workloads {
				continue
			}
			if r.Kind == "PersistentVolumeClaim" {
				if err := b.checkPVCConsumers(ctx, true, live); err != nil {
					return err
				}
				if selection != nil {
					current, err := b.get(ctx, r)
					if err != nil || current == nil || text(current.metadata(), "resourceVersion") != text(object.metadata(), "resourceVersion") {
						return errors.New("claim changed before deletion; preserve receipt")
					}
					if err := b.validateRedeployClaim(ctx, r, current); err != nil {
						return err
					}
				}
			}
			if !b.receipt.Uninstall.Selected[r.key()] {
				b.receipt.Uninstall.Selected[r.key()] = true
				if err := b.save(); err != nil {
					return err
				}
			}
			if err := b.deleteOwned(ctx, r, object); err != nil {
				return fmt.Errorf("uninstall incomplete; preserve receipt and retry: %w", err)
			}
			if r.Kind == "PersistentVolumeClaim" {
				delete(live, r.key())
			}
		}
		if workloads {
			for _, r := range b.receipt.Resources {
				if !r.workload() {
					continue
				}
				current, err := b.get(ctx, r)
				if err != nil {
					return err
				}
				if current != nil {
					if err := b.verify(r, current); err != nil {
						return err
					}
					return fmt.Errorf("%s deletion pending; retry before deleting other resources or data", r.key())
				}
			}
			if deleteData {
				if err := b.checkPVCConsumers(ctx, true, live); err != nil {
					return err
				}
			}
		}
	}
	for _, r := range b.receipt.Resources {
		if !selected(r) {
			continue
		}
		current, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if current != nil {
			if err := b.verify(r, current); err != nil {
				return err
			}
			return fmt.Errorf("%s deletion pending; preserve receipt and retry", r.key())
		}
	}
	if !b.receipt.Uninstall.Completed {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return err
		}
		b.receipt.Uninstall.ArchiveID = hex.EncodeToString(id)
		b.receipt.Uninstall.Completed = true
		if err := b.save(); err != nil {
			return err
		}
	}
	if err := b.archiveCompletedReceipt(); err != nil {
		return err
	}
	fmt.Fprintf(b.controller.Out, "Uninstalled %s; receipt and retained resources preserved\n", b.receipt.Stack)
	return nil
}

func sameSelection(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if _, ok := b[key]; !ok {
			return false
		}
	}
	return true
}

func uninstallSelected(r resourceRecord, deleteData bool) bool {
	return r.Kind != "Namespace" && r.Kind != "PersistentVolume" &&
		(r.Kind != "PersistentVolumeClaim" || deleteData)
}

func validUninstallJournal(receipt stackReceipt) bool {
	j := receipt.Uninstall
	if j == nil {
		return !receipt.Uninstalling
	}
	if !receipt.Uninstalling || j.Selected == nil {
		return false
	}
	if j.Completed {
		id, err := hex.DecodeString(j.ArchiveID)
		if err != nil || len(id) != 16 || hex.EncodeToString(id) != j.ArchiveID {
			return false
		}
	} else if j.ArchiveID != "" {
		return false
	}
	expected := map[string]bool{}
	for _, r := range receipt.Resources {
		if uninstallSelected(r, j.DeleteData) {
			expected[r.key()] = true
		}
	}
	if !j.Redeploy && len(expected) != len(j.Selected) {
		return false
	}
	if j.Redeploy {
		hash, err := hex.DecodeString(j.DesiredDigest)
		if !j.DeleteData || err != nil || len(hash) != 32 || hex.EncodeToString(hash) != j.DesiredDigest {
			return false
		}
		for _, r := range receipt.Resources {
			if r.Kind != "PersistentVolumeClaim" && r.Kind != "Secret" && uninstallSelected(r, true) {
				if _, exists := j.Selected[r.key()]; !exists {
					return false
				}
			}
			if r.Kind == "Secret" {
				if _, exists := j.Selected[r.key()]; exists {
					return false
				}
			}
		}
	}
	if !j.Redeploy && j.DesiredDigest != "" {
		return false
	}
	for key := range j.Selected {
		if !expected[key] {
			return false
		}
		if j.Completed && !j.Selected[key] {
			return false
		}
	}
	return true
}

func (b *kubernetesBackend) deleteOwned(ctx context.Context, r resourceRecord, object kubeObject) error {
	plurals := map[string]string{
		"Service": "services", "ConfigMap": "configmaps", "Secret": "secrets",
		"ServiceAccount": "serviceaccounts", "PersistentVolumeClaim": "persistentvolumeclaims",
		"Deployment": "deployments", "CiliumNetworkPolicy": "ciliumnetworkpolicies",
		"IngressRoute": "ingressroutes", "Role": "roles", "RoleBinding": "rolebindings",
		"ClusterRole": "clusterroles", "ClusterRoleBinding": "clusterrolebindings",
	}
	plural := plurals[r.Kind]
	if plural == "" || !allowedResource(r) {
		return errors.New("unsupported uninstall resource")
	}
	prefix := "/api/" + r.APIVersion
	if strings.Contains(r.APIVersion, "/") {
		prefix = "/apis/" + r.APIVersion
	}
	if r.Namespace != "" {
		prefix += "/namespaces/" + url.PathEscape(r.Namespace)
	}
	path := prefix + "/" + plural + "/" + url.PathEscape(r.Name)
	options := map[string]any{
		"apiVersion": "v1", "kind": "DeleteOptions",
		"preconditions": map[string]string{"uid": r.UID, "resourceVersion": text(object.metadata(), "resourceVersion")},
	}
	if r.workload() {
		options["propagationPolicy"] = "Foreground"
	}
	body, err := json.Marshal(options)
	if err != nil {
		return err
	}
	// Never expose raw API responses or diagnostics, especially for Secrets.
	if err := b.kubectlWithInput(ctx, bytes.NewReader(body), io.Discard, io.Discard, "delete", "--raw", path, "-f", "-"); err != nil {
		return fmt.Errorf("could not delete %s; identity may have changed", r.key())
	}
	return nil
}
