package conversion

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ServiceAccess is an explicit per-service identity, not inferred from an image.
type ServiceAccess struct {
	AutomountServiceAccountToken bool               `yaml:"automountServiceAccountToken"`
	Permissions                  []AccessPermission `yaml:"permissions"`
}

type AccessPermission struct {
	Scope string       `yaml:"scope"`
	Rules []AccessRule `yaml:"rules"`
}

type AccessRule struct {
	APIGroups     []string `yaml:"apiGroups"`
	Resources     []string `yaml:"resources"`
	Verbs         []string `yaml:"verbs"`
	ResourceNames []string `yaml:"resourceNames,omitempty"`
}

// Initial supported discovery/metadata surface. Unknown resources are rejected:
// read verbs alone do not make Secret, proxy, log or custom-resource access safe.
var accessResources = map[string]map[string]bool{
	"":                     {"pods": false, "namespaces": true, "nodes": true, "services": false, "endpoints": false},
	"apps":                 {"deployments": false, "replicasets": false, "statefulsets": false, "daemonsets": false},
	"batch":                {"jobs": false, "cronjobs": false},
	"networking.k8s.io":    {"ingresses": false},
	"traefik.io":           {"ingressroutes": false},
	"metrics.k8s.io":       {"pods": false, "nodes": true},
	"apiextensions.k8s.io": {"customresourcedefinitions": true, "customresourcedefinitions/status": true},
}

func ValidateServiceAccess(access ServiceAccess) error {
	if len(access.Permissions) == 0 {
		return fmt.Errorf("access requires at least one permission")
	}
	scopes := map[string]bool{}
	for _, permission := range access.Permissions {
		if (permission.Scope != "namespace" && permission.Scope != "cluster") || scopes[permission.Scope] || len(permission.Rules) == 0 {
			return fmt.Errorf("access requires unique namespace/cluster scopes with nonempty rules")
		}
		scopes[permission.Scope] = true
		for _, rule := range permission.Rules {
			if len(rule.APIGroups) == 0 || len(rule.Resources) == 0 || len(rule.Verbs) == 0 {
				return fmt.Errorf("access rules require apiGroups, resources and verbs")
			}
			for _, values := range [][]string{rule.APIGroups, rule.Resources, rule.Verbs, rule.ResourceNames} {
				seen := map[string]bool{}
				for _, value := range values {
					if seen[value] || strings.Contains(value, "*") {
						return fmt.Errorf("duplicate or wildcard access entry")
					}
					seen[value] = true
				}
			}
			for _, verb := range rule.Verbs {
				if verb != "get" && verb != "list" && verb != "watch" {
					return fmt.Errorf("access supports only get, list and watch")
				}
				if len(rule.ResourceNames) > 0 && verb != "get" {
					return fmt.Errorf("resourceNames currently supports get only; list/watch require client field selectors")
				}
			}
			for _, name := range rule.ResourceNames {
				if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/%") {
					return fmt.Errorf("invalid resourceNames entry")
				}
			}
			for _, group := range rule.APIGroups {
				for _, resource := range rule.Resources {
					cluster, supported := accessResources[group][resource]
					if !supported || (cluster && permission.Scope != "cluster") {
						return fmt.Errorf("unsupported access resource or scope: %s/%s", group, resource)
					}
					if group == "apiextensions.k8s.io" && (len(rule.ResourceNames) == 0 || !slices.Equal(rule.Verbs, []string{"get"})) {
						return fmt.Errorf("CRD inspection requires named get-only access")
					}
				}
			}
		}
	}
	return nil
}

func accessName(namespace, service string) string {
	sum := sha256.Sum256([]byte(namespace + "\x00" + service))
	return fmt.Sprintf("access-%x", sum[:12])
}

func attachServiceAccess(deployments map[string]*appsv1.Deployment, namespace string, options Options) ([]runtime.Object, error) {
	if len(options.Access) > 0 && options.AutomountServiceAccountToken {
		return nil, fmt.Errorf("per-service access cannot be combined with global token mounting")
	}
	var objects []runtime.Object
	for _, service := range sortedStrings(options.Access) {
		if slices.Contains(options.InitServices, service) {
			return nil, fmt.Errorf("access cannot select a Compose initializer")
		}
		access := options.Access[service]
		deployment := deployments[service]
		if deployment == nil {
			return nil, fmt.Errorf("access must select an existing non-initializer service")
		}
		if err := ValidateServiceAccess(access); err != nil {
			return nil, err
		}
		pod := &deployment.Spec.Template.Spec
		if len(pod.InitContainers) != 0 {
			return nil, fmt.Errorf("per-service access with initializers is unsupported; Pod identities are shared")
		}
		name := accessName(namespace, service)
		if len(validation.IsDNS1123Label(name)) != 0 {
			return nil, fmt.Errorf("invalid generated access identity")
		}
		pod.ServiceAccountName = name
		token := access.AutomountServiceAccountToken
		pod.AutomountServiceAccountToken = &token
		if token {
			if err := validateServiceAccountMounts(service, *pod); err != nil {
				return nil, err
			}
		}
		noToken := false
		meta := metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels(namespace, service)}
		objects = append(objects, &corev1.ServiceAccount{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"}, ObjectMeta: meta, AutomountServiceAccountToken: &noToken})
		for _, permission := range access.Permissions {
			var rules []rbacv1.PolicyRule
			for _, rule := range permission.Rules {
				rules = append(rules, rbacv1.PolicyRule{APIGroups: rule.APIGroups, Resources: rule.Resources, Verbs: rule.Verbs, ResourceNames: rule.ResourceNames})
			}
			roleMeta := metav1.ObjectMeta{Name: name + "-" + permission.Scope, Namespace: namespace, Labels: labels(namespace, service)}
			subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: namespace}}
			ref := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: roleMeta.Name}
			if permission.Scope == "cluster" {
				roleMeta.Namespace = ""
				ref.Kind = "ClusterRole"
				objects = append(objects,
					&rbacv1.ClusterRole{TypeMeta: metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRole"}, ObjectMeta: roleMeta, Rules: rules},
					&rbacv1.ClusterRoleBinding{TypeMeta: metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRoleBinding"}, ObjectMeta: roleMeta, RoleRef: ref, Subjects: subjects})
			} else {
				objects = append(objects,
					&rbacv1.Role{TypeMeta: metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "Role"}, ObjectMeta: roleMeta, Rules: rules},
					&rbacv1.RoleBinding{TypeMeta: metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "RoleBinding"}, ObjectMeta: roleMeta, RoleRef: ref, Subjects: subjects})
			}
		}
	}
	return objects, nil
}
