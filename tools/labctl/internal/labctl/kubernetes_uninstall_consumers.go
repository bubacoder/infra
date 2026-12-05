package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
)

// This is a point-in-time check, not a lock against other cluster writers.
func (b *kubernetesBackend) checkPVCConsumers(ctx context.Context, afterWorkloads bool) error {
	claims := map[string]bool{}
	namespace := ""
	deployments := map[string]resourceRecord{}
	for _, r := range b.receipt.Resources {
		if r.Kind == "PersistentVolumeClaim" {
			claims[r.Name] = true
			namespace = r.Namespace
		}
		if r.workload() {
			deployments[r.UID] = r
		}
	}
	if len(claims) == 0 {
		return nil
	}
	if namespace == "" {
		return errors.New("PVC consumer namespace missing")
	}
	var out bytes.Buffer
	if err := b.kubectlWithDiagnostics(ctx, &out, io.Discard, "get",
		"pods,replicationcontrollers,replicasets,deployments,statefulsets,daemonsets,jobs,cronjobs",
		"--namespace", namespace, "-o", "json"); err != nil {
		return errors.New("cannot inspect PVC consumers; preserve receipt")
	}
	var list struct {
		Kind  string       `json:"kind"`
		Items []kubeObject `json:"items"`
	}
	if json.Unmarshal(out.Bytes(), &list) != nil || list.Kind != "List" || list.Items == nil {
		return errors.New("invalid PVC consumer list")
	}
	objects := map[string]kubeObject{}
	versions := map[string]string{"Pod": "v1", "ReplicationController": "v1", "ReplicaSet": "apps/v1",
		"Deployment": "apps/v1", "StatefulSet": "apps/v1", "DaemonSet": "apps/v1",
		"Job": "batch/v1", "CronJob": "batch/v1"}
	for _, object := range list.Items {
		meta := object.metadata()
		uid := text(meta, "uid")
		if versions[text(object, "kind")] == "" || versions[text(object, "kind")] != text(object, "apiVersion") ||
			text(meta, "name") == "" || text(meta, "namespace") != namespace || uid == "" || objects[uid] != nil {
			return errors.New("invalid PVC consumer identity")
		}
		spec, ok := object["spec"].(map[string]any)
		if !ok {
			return errors.New("invalid PVC consumer spec")
		}
		if text(object, "kind") != "Pod" {
			if text(object, "kind") == "CronJob" {
				job, ok := spec["jobTemplate"].(map[string]any)
				if !ok {
					return errors.New("invalid CronJob template")
				}
				spec, ok = job["spec"].(map[string]any)
				if !ok {
					return errors.New("invalid CronJob spec")
				}
			}
			template, ok := spec["template"].(map[string]any)
			if !ok {
				return errors.New("invalid PVC consumer template")
			}
			if _, ok := template["spec"].(map[string]any); !ok {
				return errors.New("invalid PVC consumer Pod spec")
			}
		}
		objects[uid] = object
		if r, ok := deployments[uid]; ok && text(object, "kind") == "Deployment" {
			if reference(object).key() != r.key() || b.verify(r, object) != nil {
				return errors.New("recorded Deployment identity changed during PVC inspection")
			}
		}
	}
	for _, object := range list.Items {
		uses, err := pvcReferences(object["spec"], claims)
		if err != nil {
			return err
		}
		owned := pvcOwnedDeployment(object, objects, deployments)
		if uses && (afterWorkloads || !owned) {
			return errors.New("foreign, ambiguous, or remaining PVC consumer; preserve receipt")
		}
		if afterWorkloads && text(object, "kind") == "Pod" && owned {
			return errors.New("dependent Pod remains; preserve receipt and retry")
		}
		if afterWorkloads && text(object, "kind") == "Pod" && !owned {
			rawRefs, exists := object.metadata()["ownerReferences"]
			refs, valid := rawRefs.([]any)
			if exists && !valid {
				return errors.New("invalid Pod ownership; preserve receipt")
			}
			for _, raw := range refs {
				ref, ok := raw.(map[string]any)
				if !ok {
					return errors.New("ambiguous Pod ownership; preserve receipt")
				}
				if ref["controller"] == true && text(ref, "kind") == "ReplicaSet" && objects[text(ref, "uid")] == nil {
					return errors.New("cannot resolve Pod owner; preserve receipt")
				}
			}
		}
	}
	return nil
}

func pvcReferences(value any, claims map[string]bool) (bool, error) {
	found := false
	switch x := value.(type) {
	case map[string]any:
		for key, child := range x {
			switch key {
			case "persistentVolumeClaim":
				ref, ok := child.(map[string]any)
				if !ok || text(ref, "claimName") == "" {
					return false, errors.New("invalid PVC volume reference")
				}
				if claims[text(ref, "claimName")] {
					found = true
				}
			case "ephemeral", "volumeClaimTemplates":
				// Generated claim names require controller-specific reasoning.
				if list, ok := child.([]any); child != nil && (!ok || len(list) != 0) {
					return false, errors.New("cannot safely assess generated PVC consumer")
				}
			case "volumes":
				volumes, ok := child.([]any)
				if !ok {
					return false, errors.New("invalid Pod volumes")
				}
				for _, volume := range volumes {
					if _, ok := volume.(map[string]any); !ok {
						return false, errors.New("invalid Pod volume")
					}
				}
			}
			nested, err := pvcReferences(child, claims)
			if err != nil {
				return false, err
			}
			found = found || nested
		}
	case []any:
		for _, child := range x {
			nested, err := pvcReferences(child, claims)
			if err != nil {
				return false, err
			}
			found = found || nested
		}
	}
	return found, nil
}

// Resolve only controller references with matching UID, kind, name and version.
// The receipt's Deployment UID is the trust anchor, even after it disappears.
func pvcOwnedDeployment(object kubeObject, objects map[string]kubeObject, deployments map[string]resourceRecord) bool {
	seen := map[string]bool{}
	for depth := 0; depth < 4; depth++ {
		r := reference(object)
		uid := text(object.metadata(), "uid")
		if expected, ok := deployments[uid]; ok && uid != "" && r.key() == expected.key() {
			return true
		}
		if seen[uid] {
			return false
		}
		seen[uid] = true
		refs, ok := object.metadata()["ownerReferences"].([]any)
		if !ok {
			return false
		}
		var owner map[string]any
		for _, raw := range refs {
			ref, ok := raw.(map[string]any)
			if !ok {
				return false
			}
			if ref["controller"] == true {
				if owner != nil {
					return false
				}
				owner = ref
			}
		}
		if owner == nil {
			return false
		}
		id := text(owner, "uid")
		if expected, ok := deployments[id]; ok && id != "" && text(owner, "kind") == expected.Kind &&
			text(owner, "apiVersion") == expected.APIVersion && text(owner, "name") == expected.Name &&
			r.Namespace == expected.Namespace {
			return true
		}
		next := objects[id]
		if next == nil || text(next, "kind") != text(owner, "kind") ||
			text(next, "apiVersion") != text(owner, "apiVersion") ||
			text(next.metadata(), "name") != text(owner, "name") {
			return false
		}
		object = next
	}
	return false
}
