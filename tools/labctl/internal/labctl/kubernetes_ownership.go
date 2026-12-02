package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

func (b *kubernetesBackend) verify(r resourceRecord, live kubeObject) error {
	if live == nil {
		if r.UID != "" {
			return fmt.Errorf("%s is missing; refusing automatic replacement", r.key())
		}
		return nil
	}
	if r.UID != "" && text(live.metadata(), "uid") != r.UID {
		return fmt.Errorf("%s UID changed; refusing takeover", r.key())
	}
	// Existing namespaces are retained infrastructure, never updated or owned.
	if r.Kind == "Namespace" && (r.UID != "" || b.fresh) {
		return nil
	}
	labels, _ := live.metadata()["labels"].(map[string]any)
	annotations, _ := live.metadata()["annotations"].(map[string]any)
	if text(labels, ownerLabel) != b.receipt.Owner || text(labels, managerLabel) != fieldManager ||
		text(annotations, stackAnnotation) != b.receipt.Stack {
		return fmt.Errorf("%s is not owned by this stack receipt; adoption is unsupported", r.key())
	}
	return nil
}

// Transfer only this tool's legacy field managers. Editing managedFields alone
// does not change replicas. The later SSA omits replicas and cannot default them.
func (b *kubernetesBackend) migrateApplyOwnership(ctx context.Context, object kubeObject) error {
	r := reference(object)
	r.UID = text(object.metadata(), "uid")
	current, err := b.get(ctx, r)
	if err != nil {
		return err
	}
	if err := b.verify(r, current); err != nil {
		return err
	}
	if text(current.metadata(), "resourceVersion") != text(object.metadata(), "resourceVersion") {
		return errors.New("resource version changed before apply")
	}
	fields, _ := current.metadata()["managedFields"].([]any)
	var kept []any
	merged := map[string]any{}
	changed := false
	for _, raw := range fields {
		entry, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid managed field entry")
		}
		manager := text(entry, "manager")
		eligible := text(entry, "subresource") == "" && text(entry, "apiVersion") == r.APIVersion &&
			(manager == "kubectl-client-side-apply" || manager == "kubectl" || manager == "labctl-create" || manager == "labctl")
		if !eligible {
			// kubectl can attempt client-side migration even for a custom SSA
			// manager if an Update manager still owns the last-applied field.
			// Never let its refresh/retry loop migrate somebody else's owner.
			owned, _ := entry["fieldsV1"].(map[string]any)
			meta, _ := owned["f:metadata"].(map[string]any)
			annotations, _ := meta["f:annotations"].(map[string]any)
			if _, exists := annotations["f:kubectl.kubernetes.io/last-applied-configuration"]; exists && text(entry, "operation") == "Update" {
				return errors.New("unsupported last-applied owner; explicit ownership review required")
			}
			kept = append(kept, raw)
			continue
		}
		owned, ok := entry["fieldsV1"].(map[string]any)
		if !ok {
			return errors.New("unsupported managed field encoding")
		}
		if r.workload() {
			if spec, ok := owned["f:spec"].(map[string]any); ok {
				if _, exists := spec["f:replicas"]; exists {
					delete(spec, "f:replicas")
					if len(spec) == 0 {
						delete(owned, "f:spec")
					}
					changed = true
				}
			}
		}
		if manager != "labctl" || text(entry, "operation") != "Apply" {
			changed = true
		}
		mergeFieldSet(merged, owned)
	}
	if !changed {
		return nil
	}
	kept = append(kept, map[string]any{"manager": "labctl", "operation": "Apply", "apiVersion": r.APIVersion, "fieldsType": "FieldsV1", "fieldsV1": merged})
	patch, _ := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": r.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": text(current.metadata(), "resourceVersion")},
		{"op": "replace", "path": "/metadata/managedFields", "value": kept},
	})
	args := []string{"patch", r.resource(), r.Name, "--type=json", "-o=json", "-p", string(patch)}
	if r.Namespace != "" {
		args = append(args, "--namespace", r.Namespace)
	}
	var out bytes.Buffer
	diagnostics := b.controller.Err
	if r.Kind == "Secret" {
		diagnostics = io.Discard
	}
	if err := b.kubectlWithDiagnostics(ctx, &out, diagnostics, args...); err != nil {
		if r.Kind == "Secret" {
			return errors.New("could not verify Secret field ownership")
		}
		return err
	}
	var patched kubeObject
	if json.Unmarshal(out.Bytes(), &patched) != nil || reference(patched).key() != r.key() ||
		text(patched.metadata(), "uid") == "" || text(patched.metadata(), "resourceVersion") == "" {
		return errors.New("ownership patch returned no valid resource identity")
	}
	if err := b.verify(r, patched); err != nil {
		return err
	}
	object.metadata()["resourceVersion"] = text(patched.metadata(), "resourceVersion")
	return nil
}

func mergeFieldSet(dst, src map[string]any) {
	for key, value := range src {
		if nested, ok := value.(map[string]any); ok {
			target, _ := dst[key].(map[string]any)
			if target == nil {
				target = map[string]any{}
				dst[key] = target
			}
			mergeFieldSet(target, nested)
		}
	}
}
