package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter"
	"gopkg.in/yaml.v3"
)

// convert passes only explicit inputs and secret references to the engine.
func (b *kubernetesBackend) convert(ctx context.Context, compose string) ([]kubeObject, error) {
	options := konverter.Options{
		ComposeFile:       compose,
		ConfigFiles:       b.options.ConverterConfigs,
		Environment:       b.options.Environment,
		ClusterEnvPath:    b.options.ClusterEnvPath,
		EnvOverlayPath:    b.options.EnvOverlayPath,
		LoggingPolicy:     b.options.LoggingPolicy,
		DependencyPolicy:  b.options.DependencyPolicy,
		SecretMounts:      make(map[string]konverter.SecretReference, len(b.options.SecretMounts)),
		SecretEnvironment: make(map[string]map[string]konverter.SecretReference, len(b.options.SecretEnvironment)),
	}
	for name, ref := range b.options.SecretMounts {
		options.SecretMounts[name] = konverter.SecretReference{Name: ref.Name, Key: ref.Key}
	}
	for service, refs := range b.options.SecretEnvironment {
		options.SecretEnvironment[service] = map[string]konverter.SecretReference{}
		for name, ref := range refs {
			options.SecretEnvironment[service][name] = konverter.SecretReference{Name: ref.Name, Key: ref.Key}
		}
	}
	convert := konverter.Convert
	if b.controller.convert != nil {
		convert = b.controller.convert
	}
	result, err := convert(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("conversion failed: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(b.controller.Err, "Warning:", warning)
	}
	return b.decode(result.Manifest)
}

// Only fixed, input-independent validation diagnostics use this type, so the
// offline preview can report them without relaying private inputs.
type conversionValidationError string

func (e conversionValidationError) Error() string { return string(e) }

func desiredReplicas(object kubeObject) (int, error) {
	spec, _ := object["spec"].(map[string]any)
	data, err := json.Marshal(spec["replicas"])
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(string(data))
}

// decode independently validates the converter's deployment trust boundary.
// In particular, generated Secrets are forbidden; labctl supplies its own.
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
			return nil, conversionValidationError("invalid converter output")
		}
		object := kubeObject(raw)
		r := reference(object)
		if !allowedResource(r) || r.Kind == "Secret" || r.Name == "" || object.metadata() == nil ||
			strings.ContainsAny(r.Name, "/\\") || seen[r.key()] {
			return nil, conversionValidationError("unsupported, unnamed or duplicate generated resource")
		}
		seen[r.key()] = true
		if r.Kind == "Namespace" {
			if namespace != "" || r.Namespace != "" || r.Name == "default" ||
				strings.HasPrefix(r.Name, "kube-") {
				return nil, conversionValidationError("expected one non-system stack namespace")
			}
			namespace = r.Name
		}
		if r.workload() {
			if replicas, err := desiredReplicas(object); err != nil || replicas < 0 {
				return nil, conversionValidationError("Deployment must have an explicit nonnegative replica count")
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
		return nil, conversionValidationError("converter output requires a namespace and at least one Deployment")
	}
	for _, object := range objects {
		r := reference(object)
		if !clusterScopedResource(r) && r.Namespace != namespace {
			return nil, conversionValidationError("generated resources must use the stack namespace")
		}
		if clusterScopedResource(r) && r.Namespace != "" {
			return nil, conversionValidationError("cluster-scoped resources must not specify a namespace")
		}
	}
	if err := validateAccessObjects(objects, namespace); err != nil {
		return nil, err
	}
	// Establish storage, config and network boundaries before starting Pods.
	slices.SortStableFunc(objects, func(a, b kubeObject) int {
		return resourceApplyOrder(reference(a).Kind) - resourceApplyOrder(reference(b).Kind)
	})
	return objects, nil
}

func resourceApplyOrder(kind string) int {
	switch kind {
	case "Namespace":
		return 0
	case "PersistentVolume":
		return 1
	case "PersistentVolumeClaim":
		return 2
	case "ServiceAccount", "Role", "ClusterRole":
		return 3
	case "RoleBinding", "ClusterRoleBinding":
		return 4
	case "Deployment":
		return 6
	default:
		return 5
	}
}
