package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func (b *kubernetesBackend) start(ctx context.Context, compose string) error {
	dir, err := os.MkdirTemp("", "labctl-convert-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // Only this invocation's private conversion directory.
	objects, err := b.convert(ctx, compose, dir)
	if err != nil {
		return err
	}
	objects, err = b.addManagedSecrets(objects)
	if err != nil {
		return err
	}
	entries, err := catalogDescriptors(objects)
	if err != nil {
		return err
	}
	// Budget for server-assigned UIDs before any cluster writes.
	for i := range entries {
		entries[i].Workload.UID = strings.Repeat("x", 128)
	}
	catalogPreview, err := json.MarshalIndent(b.catalogRecord(entries), "", "  ")
	if err != nil || len(catalogPreview) >= catalogRecordLimit {
		return errors.New("catalog record exceeds 1 MiB")
	}
	if _, err := b.checkCatalogDestination(); err != nil {
		return err
	}
	if err := b.verifyCatalogSources(ctx, objects); err != nil {
		return err
	}
	newSecrets := map[string]bool{}
	if len(b.receipt.Resources) != 0 {
		expected := map[string]resourceRecord{}
		for _, r := range b.receipt.Resources {
			expected[r.key()] = r
		}
		for _, object := range objects {
			r := reference(object)
			if _, ok := expected[r.key()]; ok {
				delete(expected, r.key())
			} else if r.Kind == "Secret" {
				newSecrets[r.key()] = true
			} else {
				return errors.New("generated resource set changed; pruning/adoption is unsupported")
			}
		}
		if len(expected) != 0 {
			return errors.New("generated resource set changed; pruning/adoption is unsupported")
		}
	} else {
		if b.reinstall {
			if err := validateRetainedResources(objects, b.retained); err != nil {
				return err
			}
		}
		for _, object := range objects {
			b.receipt.Resources = append(b.receipt.Resources, reference(object))
		}
	}
	// Check the entire ownership set before the first mutation.
	live := make(map[string]kubeObject)
	for i, r := range b.receipt.Resources {
		object, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		// A UID-less receipt only proves an intention to create, not that an
		// existing object came from our create. A collision and a crash after a
		// successful create are indistinguishable; neither permits adoption.
		if b.reinstall {
			prior, retained := b.retained[r.key()]
			if retained {
				if object == nil || prior.UID == "" {
					return fmt.Errorf("%s retained identity unavailable; refusing replacement", r.key())
				}
				r.UID = prior.UID
				b.receipt.Resources[i].UID = prior.UID
			} else if object != nil {
				return fmt.Errorf("%s exists without retained receipt identity; refusing adoption", r.key())
			}
		}
		if r.Kind == "Secret" && r.UID == "" && object != nil {
			return errors.New("Secret exists without a recorded UID; retain receipt and review identity")
		}
		if !b.fresh && r.Kind != "Namespace" && r.UID == "" && object != nil {
			return fmt.Errorf("%s exists without a recorded UID; retain receipt and review identity", r.key())
		}
		if err := b.verify(r, object); err != nil {
			return err
		}
		if object != nil && !r.retained() {
			if err := rejectAmbiguousFieldManagers(object); err != nil {
				return err
			}
		}
		live[r.key()] = object
		if object != nil {
			b.receipt.Resources[i].UID = text(object.metadata(), "uid")
		}
	}
	// Newly declared Secrets are create-only additions, never adoption, even if
	// an existing object happens to carry matching ownership labels.
	for _, object := range objects {
		r := reference(object)
		if !newSecrets[r.key()] {
			continue
		}
		current, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if current != nil {
			return errors.New("new managed Secret already exists; adoption is unsupported")
		}
		b.receipt.Resources = append(b.receipt.Resources, r)
		live[r.key()] = nil
	}
	if err := prepareSecretRollouts(objects, live, b.options.RetireSecretKeys); err != nil {
		return err
	}
	if err := b.checkRetirementConsumers(ctx, objects); err != nil {
		return err
	}
	if err := b.save(); err != nil {
		return err
	}
	// Namespace first; Kubernetes cannot server-dry-run namespaced objects until
	// it exists. Namespace and data objects are create-only and never deleted.
	for _, object := range objects {
		r := reference(object)
		if r.Kind == "Namespace" && live[r.key()] == nil {
			if err := b.writeObject(ctx, dir, object, false, true); err != nil {
				return err
			}
			if err := b.writeObject(ctx, dir, object, false, false); err != nil {
				return err
			}
			r.UID = text(object.metadata(), "uid")
			if err := b.saveResourceUID(r, r.UID); err != nil {
				return err
			}
			live[r.key()], err = b.get(ctx, r)
			if err != nil || live[r.key()] == nil {
				return errors.New("could not verify created namespace; retain receipt and retry")
			}
			if err := b.verify(r, live[r.key()]); err != nil {
				return err
			}
		}
	}
	// Validate all remaining operations on the API before applying any of them.
	for _, object := range objects {
		r := reference(object)
		current := live[r.key()]
		if r.retained() && current != nil {
			if r.Kind != "Namespace" {
				fmt.Fprintf(b.controller.Out, "Retaining %s unchanged (storage is create-only)\n", r.key())
			}
			continue
		}
		if current != nil {
			object.metadata()["resourceVersion"] = text(current.metadata(), "resourceVersion")
			object.metadata()["uid"] = text(current.metadata(), "uid")
		}
		transition := needsRecreateTransition(object, current)
		if transition {
			if _, err := b.transitionToRecreate(ctx, r, current, true); err != nil {
				return err
			}
		}
		spec, _ := object["spec"].(map[string]any)
		var desiredStrategy any
		if transition {
			desiredStrategy = spec["strategy"]
			currentSpec, _ := current["spec"].(map[string]any)
			spec["strategy"] = currentSpec["strategy"]
		}
		err := b.writeObject(ctx, dir, object, current != nil, true)
		if transition {
			spec["strategy"] = desiredStrategy
		}
		if err != nil {
			return err
		}
		if r.workload() && current != nil {
			replicas, _ := desiredReplicas(object)
			if err := b.scale(ctx, r, current, replicas, true); err != nil {
				return err
			}
		}
	}
	for _, object := range objects {
		r := reference(object)
		current := live[r.key()]
		if needsRecreateTransition(object, current) {
			r.UID = text(current.metadata(), "uid")
			patched, err := b.transitionToRecreate(ctx, r, current, false)
			if err != nil {
				return err
			}
			if err := b.verify(r, patched); err != nil {
				return err
			}
			current = patched
			live[r.key()] = current
			object.metadata()["resourceVersion"] = text(current.metadata(), "resourceVersion")
			object.metadata()["uid"] = text(current.metadata(), "uid")
		}
		if !(r.retained() && current != nil) {
			if err := b.writeObject(ctx, dir, object, current != nil, false); err != nil {
				return err
			}
			if current == nil {
				if err := b.saveResourceUID(r, text(object.metadata(), "uid")); err != nil {
					return err
				}
			}
		}
		current, err = b.get(ctx, r)
		if err != nil || current == nil {
			return fmt.Errorf("could not verify %s after apply; retain receipt and retry", r.key())
		}
		if prior := live[r.key()]; prior != nil {
			r.UID = text(prior.metadata(), "uid")
		} else {
			r.UID = text(object.metadata(), "uid")
		}
		if err := b.verify(r, current); err != nil {
			return err
		}
		if r.Kind == "Secret" {
			data, _ := current["data"].(map[string]any)
			for _, key := range b.options.RetireSecretKeys[r.Name] {
				if _, exists := data[key]; exists {
					return errors.New("retired Secret key remains after apply; retain receipt and review field ownership")
				}
			}
		}
		if r.workload() && live[r.key()] != nil {
			replicas, _ := desiredReplicas(object)
			if err := b.scale(ctx, r, current, replicas, false); err != nil {
				return err
			}
		}
		if err := b.saveResourceUID(r, text(current.metadata(), "uid")); err != nil {
			return err
		}
	}
	if err := b.publishCatalog(ctx, objects); err != nil {
		return fmt.Errorf("desired state applied but catalog publication failed; retain receipt and retry: %w", err)
	}
	fmt.Fprintf(b.controller.Out, "Started %s (desired state applied; readiness not awaited)\n", b.receipt.Stack)
	return nil
}

func validateRetainedResources(objects []kubeObject, retained map[string]resourceRecord) error {
	generated := map[string]bool{}
	for _, object := range objects {
		generated[reference(object).key()] = true
	}
	for key, resource := range retained {
		if resource.Kind != "Namespace" && !generated[key] {
			return fmt.Errorf("%s retained resource absent from generated output; refusing to discard ownership", key)
		}
	}
	return nil
}

// Generic kubectl manager names are shared with arbitrary clients. Even on a
// receipt-owned object they do not prove that the fields were written by labctl.
func rejectAmbiguousFieldManagers(object kubeObject) error {
	fields, _ := object.metadata()["managedFields"].([]any)
	for _, raw := range fields {
		entry, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid managed field entry")
		}
		if text(entry, "subresource") == "" &&
			(text(entry, "manager") == "kubectl" || text(entry, "manager") == "kubectl-client-side-apply") {
			return errors.New("generic kubectl field ownership is ambiguous; explicit ownership review required")
		}
	}
	return nil
}

// A Deployment defaulted to RollingUpdate retains rollingUpdate fields when
// SSA switches only the type. Kubernetes rejects that combination. Validate
// and perform a UID/RV-guarded atomic strategy replacement before applying
// the new template; this never changes the Pod template itself.
func needsRecreateTransition(desired, current kubeObject) bool {
	if current == nil || !reference(desired).workload() {
		return false
	}
	spec, _ := desired["spec"].(map[string]any)
	want, _ := spec["strategy"].(map[string]any)
	oldSpec, _ := current["spec"].(map[string]any)
	old, _ := oldSpec["strategy"].(map[string]any)
	return text(want, "type") == "Recreate" && old["rollingUpdate"] != nil
}

func (b *kubernetesBackend) transitionToRecreate(ctx context.Context, r resourceRecord, current kubeObject, dry bool) (kubeObject, error) {
	managed, ok := current.metadata()["managedFields"].([]any)
	if !ok {
		return nil, errors.New("Deployment strategy ownership is unavailable; refusing transition")
	}
	for _, raw := range managed {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("invalid Deployment managed fields")
		}
		if text(entry, "subresource") != "" {
			continue
		}
		fields, _ := entry["fieldsV1"].(map[string]any)
		spec, _ := fields["f:spec"].(map[string]any)
		if _, owns := spec["f:strategy"]; !owns {
			continue
		}
		manager := text(entry, "manager")
		if text(entry, "apiVersion") != r.APIVersion ||
			(manager != "labctl" && manager != "labctl-create" && manager != "kubectl" && manager != "kubectl-client-side-apply") {
			return nil, errors.New("Deployment strategy has a foreign field owner; refusing transition")
		}
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": text(current.metadata(), "uid")},
		{"op": "test", "path": "/metadata/resourceVersion", "value": text(current.metadata(), "resourceVersion")},
		{"op": "replace", "path": "/spec/strategy", "value": map[string]any{"type": "Recreate"}},
	})
	if err != nil {
		return nil, err
	}
	args := []string{"patch", r.resource(), r.Name, "--namespace", r.Namespace,
		"--type=json", "--field-manager=labctl", "-o=json", "-p", string(patch)}
	if dry {
		args = append(args, "--dry-run=server")
	}
	var output bytes.Buffer
	if err := b.kubectl(ctx, &output, args...); err != nil {
		return nil, err
	}
	if dry {
		return nil, nil
	}
	var result kubeObject
	if json.Unmarshal(output.Bytes(), &result) != nil || reference(result).key() != r.key() ||
		text(result.metadata(), "uid") == "" || text(result.metadata(), "uid") != text(current.metadata(), "uid") ||
		text(result.metadata(), "resourceVersion") == "" {
		return nil, errors.New("Deployment strategy patch returned no valid identity; retain receipt")
	}
	return result, nil
}

func (b *kubernetesBackend) writeObject(ctx context.Context, dir string, object kubeObject, existing, dry bool) error {
	// Replicas are managed with guarded JSON patches, not SSA. Otherwise a
	// scale-to-zero update can conflict with the next apply, even when both
	// operations use the same textual field-manager name.
	if existing && reference(object).workload() {
		spec := object["spec"].(map[string]any)
		replicas := spec["replicas"]
		delete(spec, "replicas")
		defer func() { spec["replicas"] = replicas }()
	}
	path := filepath.Join(dir, "object.json")
	secret := reference(object).Kind == "Secret"
	if secret {
		path = "-"
	}
	// A non-default SSA manager avoids kubectl's implicit, unguarded migration
	// writes. Existing ownership is transferred explicitly with UID/RV tests.
	args := []string{"create", "--field-manager=labctl-create", "-o=json", "-f", path}
	if existing {
		args = []string{"apply", "--server-side", "--field-manager=labctl", "-o=json", "-f", path}
		if !dry {
			if err := b.migrateApplyOwnership(ctx, object); err != nil {
				return err
			}
		}
	}
	if dry {
		args = append(args, "--dry-run=server")
		if existing {
			// Validate the desired fields before any ownership-transfer write.
			// Real applies never force conflicts.
			args = append(args, "--force-conflicts")
		}
	}
	data, err := json.Marshal(object)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if secret {
		if err := b.kubectlWithInput(ctx, bytes.NewReader(data), &out, io.Discard, args...); err != nil {
			return errors.New("could not write owned Secret")
		}
	} else {
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
		if err := b.kubectl(ctx, &out, args...); err != nil {
			return err
		}
	}
	if !dry {
		var applied kubeObject
		if json.Unmarshal(out.Bytes(), &applied) != nil || reference(applied).key() != reference(object).key() || text(applied.metadata(), "uid") == "" {
			return errors.New("write returned no valid resource identity; retain receipt")
		}
		if existing && text(applied.metadata(), "uid") != text(object.metadata(), "uid") {
			return errors.New("resource UID changed during write")
		}
		object.metadata()["uid"] = text(applied.metadata(), "uid")
	}
	return nil
}

func (b *kubernetesBackend) stop(ctx context.Context) error {
	live := map[string]kubeObject{}
	// Validate every recorded identity before stopping even one workload.
	for _, r := range b.receipt.Resources {
		object, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if r.Kind == "Secret" && r.UID == "" && object != nil {
			return errors.New("Secret exists without a recorded UID; retain receipt and review identity")
		}
		if err := b.verify(r, object); err != nil {
			return err
		}
		live[r.key()] = object
	}
	for _, r := range b.receipt.Resources {
		object := live[r.key()]
		if !r.workload() || object == nil {
			continue
		}
		if err := b.scale(ctx, r, object, 0, false); err != nil {
			return err
		}
	}
	fmt.Fprintf(b.controller.Out, "Stopped %s (replicas set to zero; resources and data retained)\n", b.receipt.Stack)
	return nil
}

func (b *kubernetesBackend) scale(ctx context.Context, r resourceRecord, object kubeObject, replicas int, dry bool) error {
	patch, _ := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": text(object.metadata(), "uid")},
		{"op": "test", "path": "/metadata/resourceVersion", "value": text(object.metadata(), "resourceVersion")},
		{"op": "replace", "path": "/spec/replicas", "value": replicas},
	})
	args := []string{"patch", r.resource(), r.Name, "--namespace", r.Namespace,
		"--type=json", "--field-manager=labctl-scale", "-p", string(patch)}
	if dry {
		args = append(args, "--dry-run=server")
	}
	return b.kubectl(ctx, b.controller.Out, args...)
}
