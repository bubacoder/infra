package labctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const annotationPrefix = "labctl.invalid"
const ownerLabel = annotationPrefix + "/owner"
const stackAnnotation = annotationPrefix + "/stack"
const managerLabel = annotationPrefix + "/managed-by"
const fieldManager = "labctl"

// Commands is deliberately separate from Docker: conversion never falls back
// to Compose and every Kubernetes call supplies its target explicitly.
type Commands interface {
	Run(context.Context, string, Invocation) error
}

type KubernetesOptions struct {
	Kubeconfig, Context, StateDir   string
	ConverterConfigs                []string
	ClusterEnvPath, EnvOverlayPath  string
	LoggingPolicy, DependencyPolicy string
	Environment                     []string
	SecretFiles                     map[string]map[string]string
	SecretEnvironment               map[string]map[string]secretReference
	SecretMounts                    map[string]secretReference
	RetireSecretKeys                map[string][]string
	ReleaseClaims                   []string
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

type kubernetesBackend struct {
	controller *Controller
	commands   Commands
	options    KubernetesOptions
	receipt    stackReceipt
	stateFile  string
	fresh      bool
	reinstall  bool
	retained   map[string]resourceRecord
}

// KubernetesService applies one explicitly selected stack; config apply uses
// the same boundary for each validated service-list entry.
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
	if err := validateSecretOptions(options.SecretFiles); err != nil {
		return err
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
	if err := b.loadReceipt(operation, stack, cluster.String()); err != nil {
		return err
	}
	if b.receipt.Uninstalling {
		if b.receipt.Uninstall != nil && b.receipt.Uninstall.Redeploy {
			return errors.New("redeploy in progress; preserve receipt and resume redeploy")
		}
		if operation != "up" || b.receipt.Uninstall == nil || !b.receipt.Uninstall.Completed {
			return errors.New("uninstall in progress; preserve receipt and resume uninstall")
		}
		if err := b.prepareReinstall(ctx); err != nil {
			return err
		}
	}
	if operation == "down" {
		return b.stop(ctx)
	}
	return b.start(ctx, filepath.Join(c.DockerStacks, category, service, service+".yaml"))
}

func allowedResource(r resourceRecord) bool {
	switch r.APIVersion + "/" + r.Kind {
	case "v1/Namespace", "v1/Service", "v1/ConfigMap", "v1/PersistentVolumeClaim",
		"v1/PersistentVolume", "v1/Secret", "v1/ServiceAccount",
		"apps/v1/Deployment", "cilium.io/v2/CiliumNetworkPolicy",
		"traefik.io/v1alpha1/IngressRoute",
		"rbac.authorization.k8s.io/v1/Role", "rbac.authorization.k8s.io/v1/RoleBinding",
		"rbac.authorization.k8s.io/v1/ClusterRole", "rbac.authorization.k8s.io/v1/ClusterRoleBinding":
		return true
	default:
		return false
	}
}

func clusterScopedResource(r resourceRecord) bool {
	return r.Kind == "Namespace" || r.Kind == "PersistentVolume" ||
		r.Kind == "ClusterRole" || r.Kind == "ClusterRoleBinding"
}
