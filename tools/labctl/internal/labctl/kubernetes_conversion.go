package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// convert uses only explicitly selected inputs. The caller owns the private
// staging directory and its cleanup, including generated manifests.
func (b *kubernetesBackend) convert(ctx context.Context, compose, dir string) ([]kubeObject, error) {
	output := filepath.Join(dir, "generated.yaml")
	args := []string{"--compose", compose, "--output", output}
	if b.options.EmbeddedApplicationLogging {
		args = append(args, "--embedded-application-logging")
	}
	names := make([]string, 0, len(b.options.SecretMounts))
	for name := range b.options.SecretMounts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ref := b.options.SecretMounts[name]
		args = append(args, "--secret-map", name+"="+ref.Name+"/"+ref.Key)
	}
	for _, config := range b.options.ConverterConfigs {
		args = append(args, "--config", config)
	}
	if len(b.options.SecretEnvironment) > 0 {
		config, err := yaml.Marshal(map[string]any{"version": 1, "secretEnvironment": b.options.SecretEnvironment})
		if err != nil {
			return nil, errors.New("could not encode secret environment references")
		}
		path := filepath.Join(dir, "secret-references.yaml")
		if err := os.WriteFile(path, config, 0600); err != nil {
			return nil, errors.New("could not stage secret environment references")
		}
		args = append(args, "--config", path)
	}
	for _, option := range []struct{ flag, value string }{
		{"--cluster-env-path", b.options.ClusterEnvPath},
		{"--env-overlay-path", b.options.EnvOverlayPath},
		{"--logging-policy", b.options.LoggingPolicy},
		{"--dependency-policy", b.options.DependencyPolicy},
	} {
		if option.value != "" {
			args = append(args, option.flag, option.value)
		}
	}
	for _, env := range b.options.Environment {
		if key, _, ok := strings.Cut(env, "="); !ok || key == "" {
			return nil, errors.New("--env requires KEY=VALUE")
		}
		args = append(args, "--env", env)
	}
	if err := b.commands.Run(ctx, b.options.Konverter, Invocation{Args: args, Stdout: b.controller.Out, Stderr: b.controller.Err}); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return nil, err
	}
	return b.decode(data)
}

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
			return nil, errors.New("invalid converter output")
		}
		object := kubeObject(raw)
		r := reference(object)
		if !allowedResource(r) || r.Kind == "Secret" || r.Name == "" || object.metadata() == nil ||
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
	if _, err := catalogDescriptors(objects); err != nil {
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
