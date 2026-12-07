package labctl

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"sort"
	"strings"
)

const secretRevisionAnnotation = "labctl.misiko.li/secret-revision"

func validSecretName(name string) bool {
	if len(name) > 253 || !secretNamePattern.MatchString(name) {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) > 63 {
			return false
		}
	}
	return true
}

func validateSecretOptions(secrets map[string]map[string]string) error {
	for name, keys := range secrets {
		if !validSecretName(name) || len(keys) == 0 {
			return errors.New("invalid secret declaration")
		}
		for key, path := range keys {
			if len(key) > 253 || !secretKeyPattern.MatchString(key) || path == "" {
				return errors.New("invalid secret file reference")
			}
		}
	}
	return nil
}

func (b *kubernetesBackend) addManagedSecrets(objects []kubeObject) ([]kubeObject, error) {
	nameset := map[string]bool{}
	for name := range b.options.SecretFiles {
		nameset[name] = true
	}
	// Omitted owned Secrets remain in the receipt and desired resource set.
	// Their existing keys are preserved unless explicitly retired.
	for _, r := range b.receipt.Resources {
		if r.APIVersion == "v1" && r.Kind == "Secret" {
			nameset[r.Name] = true
		}
	}
	if len(nameset) == 0 {
		return objects, nil
	}
	namespace := ""
	for _, object := range objects {
		if reference(object).Kind == "Namespace" {
			namespace = reference(object).Name
		}
	}
	if namespace == "" {
		return nil, errors.New("managed Secrets require a stack namespace")
	}
	names := make([]string, 0, len(nameset))
	for name := range nameset {
		names = append(names, name)
	}
	sort.Strings(names)
	secretObjects := make([]kubeObject, 0, len(names))
	for _, name := range names {
		values := map[string]any{}
		total := 0
		for key, path := range b.options.SecretFiles[name] {
			value, err := readSecretFile(path, ".")
			if err != nil {
				return nil, errors.New("could not read secret input")
			}
			total += len(value)
			if total > maxSecretFileBytes {
				return nil, errors.New("Secret exceeds size limit")
			}
			values[key] = base64.StdEncoding.EncodeToString(value)
		}
		secretObjects = append(secretObjects, kubeObject{
			"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "data": values,
			"metadata": map[string]any{
				"name": name, "namespace": namespace,
				"labels":      map[string]any{ownerLabel: b.receipt.Owner, managerLabel: fieldManager},
				"annotations": map[string]any{stackAnnotation: b.receipt.Stack},
			},
		})
	}
	// Ensure the intended managed keys are actually consumed, and never silently
	// create an unrelated Secret because of a typo in the stack profile.
	if err := validateManagedSecretConsumers(objects, b.options.SecretFiles); err != nil {
		return nil, err
	}
	// Namespace must exist first; Secrets must precede Deployments.
	out := make([]kubeObject, 0, len(objects)+len(secretObjects))
	for _, object := range objects {
		if reference(object).Kind == "Deployment" && len(secretObjects) != 0 {
			out = append(out, secretObjects...)
			secretObjects = nil
		}
		out = append(out, object)
	}
	return out, nil
}

// Consumer checks need names and keys only, never Secret values.
func validateManagedSecretConsumers(objects []kubeObject, secretFiles map[string]map[string]string) error {
	used := map[string]map[string]bool{}
	for _, object := range objects {
		for _, ref := range workloadSecretRefs(object) {
			keys, owned := secretFiles[ref[0]]
			if !owned {
				continue
			}
			if _, ok := keys[ref[1]]; !ok {
				return errors.New("workload references an undeclared managed Secret key")
			}
			if used[ref[0]] == nil {
				used[ref[0]] = map[string]bool{}
			}
			used[ref[0]][ref[1]] = true
		}
	}
	for name, keys := range secretFiles {
		for key := range keys {
			if !used[name][key] {
				return errors.New("managed Secret key is not referenced by a workload")
			}
		}
	}
	return nil
}

// Retirement is destructive at the key level. Inspect all built-in Pod
// producers and live Pods in the namespace, not just receipt workloads. This
// cannot make the check atomic with the subsequent write, or predict future
// consumers created by external controllers. Historical ReplicaSets and
// completed Jobs are checked too: they remain potential rollback or retry
// inputs, so even inactive references require explicit operator review.
func (b *kubernetesBackend) checkRetirementConsumers(ctx context.Context, objects []kubeObject) error {
	if len(b.options.RetireSecretKeys) == 0 {
		return nil
	}
	namespace := ""
	for _, object := range objects {
		if reference(object).Kind == "Namespace" {
			namespace = reference(object).Name
		}
	}
	if namespace == "" {
		return errors.New("Secret retirement requires a stack namespace")
	}
	var out bytes.Buffer
	if err := b.kubectlWithDiagnostics(ctx, &out, io.Discard, "get",
		"pods,replicationcontrollers,replicasets,deployments,statefulsets,daemonsets,jobs,cronjobs,serviceaccounts",
		"--namespace", namespace, "-o", "json"); err != nil {
		return errors.New("cannot inspect namespace Secret consumers; refusing retirement")
	}
	var list struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &list); err != nil || list.Kind != "List" || list.Items == nil {
		return errors.New("invalid namespace consumer list; refusing retirement")
	}
	for _, item := range list.Items {
		meta, _ := item["metadata"].(map[string]any)
		switch text(item, "kind") {
		case "Pod", "ReplicationController", "ReplicaSet", "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob", "ServiceAccount":
		default:
			return errors.New("invalid namespace consumer list; refusing retirement")
		}
		if text(item, "apiVersion") == "" || text(meta, "name") == "" || text(meta, "namespace") != namespace {
			return errors.New("invalid namespace consumer list; refusing retirement")
		}
		for name, keys := range b.options.RetireSecretKeys {
			if unsupportedSecretUse(item, name) || retiredSecretReference(item, name, keys) {
				return errors.New("namespace consumer may use a retired Secret key")
			}
		}
	}
	// PersistentVolumes are cluster-scoped and can refer to a Secret in this
	// namespace independently of any Pod or PVC currently using the volume.
	out.Reset()
	if err := b.kubectlWithDiagnostics(ctx, &out, io.Discard, "get", "persistentvolumes", "-o", "json"); err != nil {
		return errors.New("cannot inspect PersistentVolume Secret consumers; refusing retirement")
	}
	var volumes struct {
		Kind  string           `json:"kind"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(out.Bytes(), &volumes); err != nil ||
		(volumes.Kind != "PersistentVolumeList" && volumes.Kind != "List") || volumes.Items == nil {
		return errors.New("invalid PersistentVolume list; refusing retirement")
	}
	for _, volume := range volumes.Items {
		meta, _ := volume["metadata"].(map[string]any)
		spec, ok := volume["spec"].(map[string]any)
		if !ok || text(meta, "name") == "" || text(meta, "namespace") != "" ||
			(text(volume, "kind") != "" && text(volume, "kind") != "PersistentVolume") ||
			(text(volume, "apiVersion") != "" && text(volume, "apiVersion") != "v1") {
			return errors.New("invalid PersistentVolume list; refusing retirement")
		}
		// In-tree sources use SecretReference (StorageOS uses ObjectReference).
		// All referenced Secret keys may be passed to the volume plugin.
		for _, source := range []string{"rbd", "iscsi", "cinder", "cephfs", "flexVolume", "scaleIO", "storageos"} {
			rawSource, exists := spec[source]
			if !exists || rawSource == nil {
				continue
			}
			fields, ok := rawSource.(map[string]any)
			if !ok {
				return errors.New("invalid PersistentVolume source; refusing retirement")
			}
			rawRef, exists := fields["secretRef"]
			if !exists || rawRef == nil {
				continue
			}
			ref, ok := rawRef.(map[string]any)
			if !ok || text(ref, "name") == "" || text(ref, "namespace") == "" {
				return errors.New("invalid PersistentVolume Secret reference; refusing retirement")
			}
			if _, retiring := b.options.RetireSecretKeys[text(ref, "name")]; retiring && text(ref, "namespace") == namespace {
				return errors.New("PersistentVolume may use a retired Secret key")
			}
		}
		if raw, exists := spec["azureFile"]; exists && raw != nil {
			azure, ok := raw.(map[string]any)
			if !ok || text(azure, "secretName") == "" {
				return errors.New("invalid PersistentVolume Azure File Secret reference; refusing retirement")
			}
			if _, retiring := b.options.RetireSecretKeys[text(azure, "secretName")]; retiring &&
				(text(azure, "secretNamespace") == "" || text(azure, "secretNamespace") == namespace) {
				// An omitted namespace defaults to the consuming Pod's namespace.
				return errors.New("PersistentVolume may use a retired Secret key")
			}
		}
		raw, exists := spec["csi"]
		if !exists || raw == nil {
			continue
		}
		csi, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid PersistentVolume CSI source; refusing retirement")
		}
		for _, field := range []string{"controllerPublishSecretRef", "nodeStageSecretRef", "nodePublishSecretRef", "controllerExpandSecretRef", "nodeExpandSecretRef"} {
			rawRef, exists := csi[field]
			if !exists || rawRef == nil {
				continue
			}
			ref, ok := rawRef.(map[string]any)
			if !ok || text(ref, "name") == "" || text(ref, "namespace") == "" {
				return errors.New("invalid PersistentVolume CSI Secret reference; refusing retirement")
			}
			if text(ref, "namespace") == namespace {
				if _, retiring := b.options.RetireSecretKeys[text(ref, "name")]; retiring {
					return errors.New("PersistentVolume may use a retired Secret key")
				}
			}
		}
	}
	return nil
}

func retiredSecretReference(value any, name string, keys []string) bool {
	switch x := value.(type) {
	case map[string]any:
		for key, child := range x {
			if key == "secretKeyRef" {
				ref, _ := child.(map[string]any)
				if text(ref, "name") == name && slices.Contains(keys, text(ref, "key")) {
					return true
				}
			}
			if retiredSecretReference(child, name, keys) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if retiredSecretReference(child, name, keys) {
				return true
			}
		}
	}
	return false
}

func workloadSecretRefs(object kubeObject) [][2]string {
	if !reference(object).workload() {
		return nil
	}
	spec, _ := object["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	pod, _ := template["spec"].(map[string]any)
	var refs [][2]string
	// Only explicit key projections mounted by a container are counted.
	// Whole-Secret and projected volumes remain unsupported for retirement.
	type mountedKey struct {
		ref  [2]string
		path string
	}
	volumes := map[string][]mountedKey{}
	rawVolumes, _ := pod["volumes"].([]any)
	for _, rawVolume := range rawVolumes {
		volume, _ := rawVolume.(map[string]any)
		secret, _ := volume["secret"].(map[string]any)
		items, _ := secret["items"].([]any)
		for _, rawItem := range items {
			item, _ := rawItem.(map[string]any)
			if text(volume, "name") != "" && text(secret, "secretName") != "" && text(item, "key") != "" && text(item, "path") != "" {
				volumes[text(volume, "name")] = append(volumes[text(volume, "name")], mountedKey{[2]string{text(secret, "secretName"), text(item, "key")}, text(item, "path")})
			}
		}
	}
	for _, kind := range []string{"containers", "initContainers"} {
		containers, _ := pod[kind].([]any)
		for _, raw := range containers {
			container, _ := raw.(map[string]any)
			mounts, _ := container["volumeMounts"].([]any)
			for _, rawMount := range mounts {
				mount, _ := rawMount.(map[string]any)
				if text(mount, "subPathExpr") != "" {
					continue
				}
				for _, item := range volumes[text(mount, "name")] {
					if subPath := text(mount, "subPath"); subPath == "" || subPath == item.path {
						refs = append(refs, item.ref)
					}
				}
			}
			env, _ := container["env"].([]any)
			for _, rawEnv := range env {
				entry, _ := rawEnv.(map[string]any)
				source, _ := entry["valueFrom"].(map[string]any)
				ref, _ := source["secretKeyRef"].(map[string]any)
				if ref != nil {
					refs = append(refs, [2]string{text(ref, "name"), text(ref, "key")})
				}
			}
		}
	}
	return refs
}

// Key-level retirement is safe only when every use of this Secret is an
// explicit environment key reference. Volumes, envFrom, and pull credentials
// may depend on keys that cannot be identified by workloadSecretRefs.
func unsupportedSecretUse(value any, name string) bool {
	switch x := value.(type) {
	case map[string]any:
		for key, child := range x {
			if key == "secretKeyRef" {
				continue
			}
			if key == "secretName" && child == name {
				return true
			}
			if key == "secret" || key == "secretRef" || key == "nodePublishSecretRef" {
				ref, _ := child.(map[string]any)
				if text(ref, "name") == name || text(ref, "secretName") == name {
					return true
				}
			}
			if key == "imagePullSecrets" {
				items, _ := child.([]any)
				for _, item := range items {
					ref, _ := item.(map[string]any)
					if text(ref, "name") == name {
						return true
					}
				}
			}
			// ServiceAccount secret lists are opaque references to whole Secrets.
			if key == "secrets" {
				items, _ := child.([]any)
				for _, item := range items {
					ref, _ := item.(map[string]any)
					if text(ref, "name") == name {
						return true
					}
				}
			}
			if unsupportedSecretUse(child, name) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if unsupportedSecretUse(child, name) {
				return true
			}
		}
	}
	return false
}

func prepareSecretRollouts(objects []kubeObject, live map[string]kubeObject, retire map[string][]string) error {
	revisions := map[string]string{}
	for name, keys := range retire {
		found := false
		for _, object := range objects {
			if reference(object).Kind == "Secret" && reference(object).Name == name {
				found = true
				desired, _ := object["data"].(map[string]any)
				current := live[reference(object).key()]
				if current == nil {
					return errors.New("Secret retirement requires an existing owned Secret")
				}
				for _, key := range keys {
					if _, ok := desired[key]; ok {
						return errors.New("cannot retire a configured Secret key")
					}
					for _, workload := range objects {
						if reference(workload).workload() && unsupportedSecretUse(workload["spec"], name) {
							return errors.New("Secret retirement does not support non-environment references")
						}
						for _, ref := range workloadSecretRefs(workload) {
							if ref[0] == name && ref[1] == key {
								return errors.New("cannot retire a referenced Secret key")
							}
						}
					}
					for _, workload := range live {
						if workload == nil || !reference(workload).workload() {
							continue
						}
						if unsupportedSecretUse(workload["spec"], name) {
							return errors.New("Secret retirement does not support non-environment references")
						}
						for _, ref := range workloadSecretRefs(workload) {
							if ref[0] == name && ref[1] == key {
								return errors.New("live workload still references a retired key")
							}
						}
					}
				}
				for _, workload := range objects {
					// Even a workload whose current template no longer references
					// the Secret may still have old Pods using a retired key.
					// This deliberately also blocks unrelated or zero-replica
					// workloads rather than guessing their rollout history.
					if !reference(workload).workload() {
						continue
					}
					actual := live[reference(workload).key()]
					if actual == nil {
						return errors.New("Secret retirement requires a ready workload")
					}
					for _, ref := range workloadSecretRefs(actual) {
						if ref[0] == name && slices.Contains(keys, ref[1]) {
							return errors.New("live workload still references a retired key")
						}
					}
					want, err := desiredReplicas(actual)
					status, _ := actual["status"].(map[string]any)
					generation, genOK := actual.metadata()["generation"].(float64)
					observed, obsOK := status["observedGeneration"].(float64)
					updated, _ := status["updatedReplicas"].(float64)
					available, _ := status["availableReplicas"].(float64)
					replicas, _ := status["replicas"].(float64)
					if err != nil || want < 1 || !genOK || !obsOK || observed < generation ||
						updated != float64(want) || available != float64(want) || replicas != float64(want) {
						return errors.New("Secret retirement requires fully rolled out workloads")
					}
				}
			}
		}
		if !found {
			return errors.New("Secret retirement requires a configured Secret")
		}
	}
	for _, object := range objects {
		r := reference(object)
		if r.Kind != "Secret" {
			continue
		}
		current := live[r.key()]
		if current != nil {
			old, _ := current["data"].(map[string]any)
			desired, _ := object["data"].(map[string]any)
			for key, value := range old {
				if _, configured := desired[key]; !configured && !slices.Contains(retire[r.Name], key) {
					desired[key] = value
				}
			}
		}
		var revision string
		oldData, _ := current["data"].(map[string]any)
		newData, _ := object["data"].(map[string]any)
		if current != nil && ((len(oldData) == 0 && len(newData) == 0) || reflect.DeepEqual(oldData, newData)) {
			annotations, _ := current.metadata()["annotations"].(map[string]any)
			revision = text(annotations, secretRevisionAnnotation)
			decoded, err := hex.DecodeString(revision)
			if err != nil || len(decoded) != 16 || hex.EncodeToString(decoded) != revision {
				return errors.New("owned Secret has an invalid revision; preserve state for review")
			}
		}
		if revision == "" {
			token := make([]byte, 16)
			if _, err := rand.Read(token); err != nil {
				return errors.New("could not generate Secret revision")
			}
			revision = hex.EncodeToString(token)
		}
		object.metadata()["annotations"].(map[string]any)[secretRevisionAnnotation] = revision
		revisions[r.Name] = revision
	}
	for _, object := range objects {
		refs := workloadSecretRefs(object)
		if len(refs) == 0 {
			continue
		}
		spec := object["spec"].(map[string]any)
		template := spec["template"].(map[string]any)
		meta, _ := template["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			template["metadata"] = meta
		}
		annotations, _ := meta["annotations"].(map[string]any)
		if annotations == nil {
			annotations = map[string]any{}
			meta["annotations"] = annotations
		}
		for _, ref := range refs {
			if revision, ok := revisions[ref[0]]; ok {
				sum := sha256.Sum256([]byte(ref[0]))
				annotations["labctl.misiko.li/secret-"+hex.EncodeToString(sum[:8])] = revision
			}
		}
	}
	return nil
}
