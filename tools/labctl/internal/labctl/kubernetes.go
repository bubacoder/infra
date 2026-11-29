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
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const ownerLabel = "labctl.misiko.li/owner"
const stackAnnotation = "labctl.misiko.li/stack"
const managerLabel = "labctl.misiko.li/managed-by"
const fieldManager = "labctl"

// Commands is deliberately separate from Docker: conversion never falls back
// to Compose and every Kubernetes call supplies its target explicitly.
type Commands interface {
	Run(context.Context, string, Invocation) error
}

type KubernetesOptions struct {
	Kubeconfig, Context, StateDir, Konverter string
	ConverterConfigs                         []string
	ClusterEnvPath, EnvOverlayPath           string
	ApplicationLogging                       string
	LoggingPolicy, DependencyPolicy          string
	Environment                              []string
}

type kubeObject map[string]any

func (o kubeObject) metadata() map[string]any {
	m, _ := o["metadata"].(map[string]any)
	return m
}

func text(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

type resourceRecord struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Namespace  string `json:"namespace,omitempty"`
	UID        string `json:"uid,omitempty"`
}

func reference(o kubeObject) resourceRecord {
	return resourceRecord{
		APIVersion: text(o, "apiVersion"), Kind: text(o, "kind"),
		Name: text(o.metadata(), "name"), Namespace: text(o.metadata(), "namespace"),
	}
}

func (r resourceRecord) key() string {
	return r.APIVersion + "/" + r.Kind + "/" + r.Namespace + "/" + r.Name
}

func (r resourceRecord) resource() string {
	// APIVersion is group/version, whereas kubectl wants Kind.group.
	if group, _, grouped := strings.Cut(r.APIVersion, "/"); grouped {
		return r.Kind + "." + group
	}
	return r.Kind
}

func (r resourceRecord) workload() bool {
	return r.APIVersion == "apps/v1" && r.Kind == "Deployment"
}

func (r resourceRecord) retained() bool {
	return r.Kind == "Namespace" || r.Kind == "PersistentVolumeClaim" || r.Kind == "PersistentVolume"
}

type stackReceipt struct {
	Version   int              `json:"version"`
	Stack     string           `json:"stack"`
	Cluster   string           `json:"clusterUID"`
	Owner     string           `json:"owner"`
	Resources []resourceRecord `json:"resources"`
}

type kubernetesBackend struct {
	controller *Controller
	commands   Commands
	options    KubernetesOptions
	receipt    stackReceipt
	stateFile  string
	fresh      bool
}

// KubernetesService supports one explicitly selected stack, not config apply.
// A receipt is written before mutation and after each successful object so
// interrupted operations can be retried without adopting unrelated resources.
func (c *Controller) KubernetesService(ctx context.Context, commands Commands, operation, stack string, options KubernetesOptions) error {
	if operation != "up" && operation != "down" {
		return errors.New("Kubernetes supports only up and down")
	}
	category, service, err := splitStack(stack)
	if err != nil {
		return err
	}
	stack = filepath.ToSlash(filepath.Join(category, service))
	if options.Context == "" || options.Kubeconfig == "" || options.StateDir == "" {
		return errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
	}
	if operation == "up" && options.Konverter == "" {
		return errors.New("Kubernetes up requires --konverter")
	}
	if err := os.MkdirAll(options.StateDir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(options.StateDir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("--state-dir must be a real private directory (mode 0700)")
	}
	// Hashing the stack avoids path traversal and separator collisions.
	key := hex.EncodeToString([]byte(stack))
	b := &kubernetesBackend{controller: c, commands: commands, options: options,
		stateFile: filepath.Join(options.StateDir, key+".json")}
	lock := b.stateFile + ".lock"
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("cannot lock stack state (retain and investigate any existing lock): %w", err)
	}
	_ = f.Close()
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
	data, err := os.ReadFile(b.stateFile)
	if err == nil {
		if json.Unmarshal(data, &b.receipt) != nil || b.receipt.Version != 1 ||
			b.receipt.Stack != stack || b.receipt.Cluster != cluster.String() ||
			b.receipt.Owner == "" || !validReceiptResources(b.receipt.Resources) {
			return errors.New("invalid stack receipt or target cluster mismatch; preserve recovery state")
		}
	} else if errors.Is(err, os.ErrNotExist) && operation == "up" {
		token := make([]byte, 16)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		b.receipt = stackReceipt{Version: 1, Stack: stack, Cluster: cluster.String(), Owner: hex.EncodeToString(token)}
		b.fresh = true
	} else {
		return fmt.Errorf("cannot load stack receipt: %w", err)
	}
	if operation == "down" {
		return b.stop(ctx)
	}
	return b.start(ctx, filepath.Join(c.DockerStacks, category, service, service+".yaml"))
}

// Resolve credentials only inside the client boundary. Never print this output:
// flatten includes private credentials and certificate contents.
func (b *kubernetesBackend) pinTarget(ctx context.Context) (string, error) {
	var out bytes.Buffer
	if err := b.kubectl(ctx, &out, "config", "view", "--minify", "--flatten", "--raw", "-o=json"); err != nil {
		return "", err
	}
	var config struct {
		Clusters []json.RawMessage `json:"clusters"`
		Contexts []json.RawMessage `json:"contexts"`
	}
	if json.Unmarshal(out.Bytes(), &config) != nil || len(config.Clusters) != 1 || len(config.Contexts) != 1 {
		return "", errors.New("cannot pin one resolved Kubernetes target")
	}
	f, err := os.CreateTemp(b.options.StateDir, ".target-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_, writeErr := f.Write(out.Bytes())
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.New("cannot persist private target snapshot")
	}
	b.options.Kubeconfig = path
	return path, nil
}

func validReceiptResources(resources []resourceRecord) bool {
	namespace, workloads := "", 0
	seen := map[string]bool{}
	for _, r := range resources {
		if !allowedResource(r) || r.Name == "" || strings.ContainsAny(r.Name, "/\\") || seen[r.key()] {
			return false
		}
		seen[r.key()] = true
		if r.Kind == "Namespace" {
			if namespace != "" || r.Namespace != "" || r.Name == "default" || strings.HasPrefix(r.Name, "kube-") {
				return false
			}
			namespace = r.Name
		}
		if r.workload() {
			workloads++
		}
	}
	for _, r := range resources {
		if !clusterScopedResource(r) && r.Namespace != namespace {
			return false
		}
		if clusterScopedResource(r) && r.Namespace != "" {
			return false
		}
	}
	return namespace != "" && workloads > 0
}

func (b *kubernetesBackend) kubectl(ctx context.Context, out io.Writer, args ...string) error {
	return b.kubectlWithDiagnostics(ctx, out, b.controller.Err, args...)
}

func (b *kubernetesBackend) kubectlWithDiagnostics(ctx context.Context, out, diagnostics io.Writer, args ...string) error {
	base := []string{"--kubeconfig", b.options.Kubeconfig, "--context", b.options.Context, "--request-timeout=30s"}
	return b.commands.Run(ctx, "kubectl", Invocation{
		Args: append(base, args...), Stdout: out, Stderr: diagnostics,
	})
}

func (b *kubernetesBackend) get(ctx context.Context, r resourceRecord) (kubeObject, error) {
	args := []string{"get", r.resource(), r.Name, "--ignore-not-found", "-o", "json"}
	if r.Namespace != "" {
		args = append(args, "--namespace", r.Namespace)
	}
	var out bytes.Buffer
	if err := b.kubectl(ctx, &out, args...); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil, nil
	}
	var object kubeObject
	if json.Unmarshal(out.Bytes(), &object) != nil || text(object.metadata(), "uid") == "" ||
		reference(object).key() != r.key() {
		return nil, errors.New("invalid resource identity returned by kubectl")
	}
	return object, nil
}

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

func (b *kubernetesBackend) save() error {
	data, err := json.MarshalIndent(b.receipt, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.stateFile), ".receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), b.stateFile)
}

func (b *kubernetesBackend) start(ctx context.Context, compose string) error {
	dir, err := os.MkdirTemp("", "labctl-convert-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // Only this invocation's private conversion directory.
	output := filepath.Join(dir, "generated.yaml")
	args := []string{"--compose", compose, "--output", output}
	for _, config := range b.options.ConverterConfigs {
		args = append(args, "--config", config)
	}
	for _, option := range []struct{ flag, value string }{
		{"--cluster-env-path", b.options.ClusterEnvPath},
		{"--env-overlay-path", b.options.EnvOverlayPath},
		{"--application-logging", b.options.ApplicationLogging},
		{"--logging-policy", b.options.LoggingPolicy},
		{"--dependency-policy", b.options.DependencyPolicy},
	} {
		if option.value != "" {
			args = append(args, option.flag, option.value)
		}
	}
	for _, env := range b.options.Environment {
		if key, _, ok := strings.Cut(env, "="); !ok || key == "" {
			return errors.New("--env requires KEY=VALUE")
		}
		args = append(args, "--env", env)
	}
	if err := b.commands.Run(ctx, b.options.Konverter, Invocation{Args: args, Stdout: b.controller.Out, Stderr: b.controller.Err}); err != nil {
		return err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return err
	}
	objects, err := b.decode(data)
	if err != nil {
		return err
	}
	if len(b.receipt.Resources) != 0 {
		expected := map[string]resourceRecord{}
		for _, r := range b.receipt.Resources {
			expected[r.key()] = r
		}
		if len(expected) != len(objects) {
			return errors.New("generated resource set changed; pruning/adoption is unsupported")
		}
		for _, object := range objects {
			if _, ok := expected[reference(object).key()]; !ok {
				return errors.New("generated resource set changed; pruning/adoption is unsupported")
			}
		}
	} else {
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
		if err := b.verify(r, object); err != nil {
			return err
		}
		live[r.key()] = object
		if object != nil {
			b.receipt.Resources[i].UID = text(object.metadata(), "uid")
		}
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
			for i := range b.receipt.Resources {
				if b.receipt.Resources[i].key() == r.key() {
					b.receipt.Resources[i].UID = r.UID
				}
			}
			if err := b.save(); err != nil {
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
		if err := b.writeObject(ctx, dir, object, current != nil, true); err != nil {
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
		if !(r.retained() && current != nil) {
			if err := b.writeObject(ctx, dir, object, current != nil, false); err != nil {
				return err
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
		if r.workload() && live[r.key()] != nil {
			replicas, _ := desiredReplicas(object)
			if err := b.scale(ctx, r, current, replicas, false); err != nil {
				return err
			}
		}
		for i := range b.receipt.Resources {
			if b.receipt.Resources[i].key() == r.key() {
				b.receipt.Resources[i].UID = text(current.metadata(), "uid")
			}
		}
		if err := b.save(); err != nil {
			return err
		}
	}
	fmt.Fprintf(b.controller.Out, "Started %s (desired state applied; readiness not awaited)\n", b.receipt.Stack)
	return nil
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
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	var out bytes.Buffer
	if err := b.kubectl(ctx, &out, args...); err != nil {
		return err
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
	args := []string{"patch", r.resource(), r.Name, "--type=json", "-p", string(patch)}
	if r.Namespace != "" {
		args = append(args, "--namespace", r.Namespace)
	}
	var out bytes.Buffer
	if err := b.kubectl(ctx, &out, args...); err != nil {
		return err
	}
	current, err = b.get(ctx, r)
	if err != nil {
		return err
	}
	if err := b.verify(r, current); err != nil {
		return err
	}
	object.metadata()["resourceVersion"] = text(current.metadata(), "resourceVersion")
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

func (b *kubernetesBackend) stop(ctx context.Context) error {
	live := map[string]kubeObject{}
	// Validate every recorded identity before stopping even one workload.
	for _, r := range b.receipt.Resources {
		object, err := b.get(ctx, r)
		if err != nil {
			return err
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

func desiredReplicas(object kubeObject) (int, error) {
	spec, _ := object["spec"].(map[string]any)
	data, err := json.Marshal(spec["replicas"])
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(string(data))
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

func (b *kubernetesBackend) decode(data []byte) ([]kubeObject, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var objects []kubeObject
	seen := map[string]bool{}
	namespace := ""
	workloads := 0
	for {
		var raw map[string]any
		if err := decoder.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			return nil, errors.New("invalid converter output")
		}
		object := kubeObject(raw)
		r := reference(object)
		if !allowedResource(r) || r.Name == "" || object.metadata() == nil ||
			strings.ContainsAny(r.Name, "/\\") || seen[r.key()] {
			return nil, errors.New("unsupported, unnamed or duplicate generated resource")
		}
		seen[r.key()] = true
		if r.Kind == "Namespace" {
			if namespace != "" || r.Namespace != "" || r.Name == "default" ||
				strings.HasPrefix(r.Name, "kube-") {
				return nil, errors.New("expected one non-system stack namespace")
			}
			namespace = r.Name
		}
		if r.workload() {
			if replicas, err := desiredReplicas(object); err != nil || replicas < 0 {
				return nil, errors.New("Deployment must have an explicit nonnegative replica count")
			}
			workloads++
		}
		for key, values := range map[string]map[string]string{
			"labels":      {ownerLabel: b.receipt.Owner, managerLabel: fieldManager},
			"annotations": {stackAnnotation: b.receipt.Stack},
		} {
			m, _ := object.metadata()[key].(map[string]any)
			if m == nil {
				m = map[string]any{}
				object.metadata()[key] = m
			}
			for k, v := range values {
				m[k] = v
			}
		}
		objects = append(objects, object)
	}
	if namespace == "" || workloads == 0 {
		return nil, errors.New("converter output requires a namespace and at least one Deployment")
	}
	for _, object := range objects {
		r := reference(object)
		if !clusterScopedResource(r) && r.Namespace != namespace {
			return nil, errors.New("generated resources must use the stack namespace")
		}
		if clusterScopedResource(r) && r.Namespace != "" {
			return nil, errors.New("cluster-scoped resources must not specify a namespace")
		}
	}
	if err := validateAccessObjects(objects, namespace); err != nil {
		return nil, err
	}
	// Establish storage, config and network boundaries before starting Pods.
	rank := func(o kubeObject) int {
		switch reference(o).Kind {
		case "Namespace":
			return 0
		case "PersistentVolume":
			return 1
		case "PersistentVolumeClaim":
			return 2
		case "Deployment":
			return 6
		case "ServiceAccount", "Role", "ClusterRole":
			return 3
		case "RoleBinding", "ClusterRoleBinding":
			return 4
		default:
			return 5
		}
	}
	slices.SortStableFunc(objects, func(a, b kubeObject) int { return rank(a) - rank(b) })
	return objects, nil
}

func allowedResource(r resourceRecord) bool {
	return map[string]bool{
		"v1/Namespace": true, "v1/Service": true, "v1/ConfigMap": true,
		"v1/PersistentVolumeClaim": true, "v1/PersistentVolume": true,
		"apps/v1/Deployment": true, "cilium.io/v2/CiliumNetworkPolicy": true,
		"traefik.io/v1alpha1/IngressRoute":                true,
		"v1/ServiceAccount":                               true,
		"rbac.authorization.k8s.io/v1/Role":               true,
		"rbac.authorization.k8s.io/v1/RoleBinding":        true,
		"rbac.authorization.k8s.io/v1/ClusterRole":        true,
		"rbac.authorization.k8s.io/v1/ClusterRoleBinding": true,
	}[r.APIVersion+"/"+r.Kind]
}

func clusterScopedResource(r resourceRecord) bool {
	return r.Kind == "Namespace" || r.Kind == "PersistentVolume" ||
		r.Kind == "ClusterRole" || r.Kind == "ClusterRoleBinding"
}
