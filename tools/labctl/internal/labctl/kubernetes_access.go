package labctl

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

var accessIdentity = regexp.MustCompile(`^access-[a-f0-9]{24}$`)

// Deliberately mirrors Konverter's initial read-only metadata surface. This is a
// separate deployment trust boundary, not permission inference from arbitrary
// converter output. Unknown resource types require review in both repositories.
var accessReadResources = map[string]map[string]bool{
	"":                     {"pods": false, "namespaces": true, "nodes": true, "services": false, "endpoints": false},
	"apps":                 {"deployments": false, "replicasets": false, "statefulsets": false, "daemonsets": false},
	"batch":                {"jobs": false, "cronjobs": false},
	"networking.k8s.io":    {"ingresses": false},
	"traefik.io":           {"ingressroutes": false},
	"metrics.k8s.io":       {"pods": false, "nodes": true},
	"apiextensions.k8s.io": {"customresourcedefinitions": true, "customresourcedefinitions/status": true},
}

func validateAccessRules(object kubeObject, cluster bool) error {
	if _, exists := object["aggregationRule"]; exists {
		return errors.New("aggregated access roles are unsupported")
	}
	labels, _ := object.metadata()["labels"].(map[string]any)
	for key := range labels {
		if strings.HasPrefix(key, "rbac.authorization.k8s.io/aggregate-to-") {
			return errors.New("access roles cannot aggregate into other roles")
		}
	}
	rules, ok := object["rules"].([]any)
	if !ok || len(rules) == 0 {
		return errors.New("access roles require resource rules")
	}
	for _, raw := range rules {
		rule, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid access rule")
		}
		for key := range rule {
			if key != "apiGroups" && key != "resources" && key != "verbs" && key != "resourceNames" {
				return errors.New("unsupported access rule field")
			}
		}
		stringsOf := func(key string, required bool) ([]string, bool) {
			raw, exists := rule[key]
			if !exists {
				return nil, !required
			}
			values, ok := raw.([]any)
			if !ok || len(values) == 0 {
				return nil, false
			}
			seen := map[string]bool{}
			result := []string{}
			for _, v := range values {
				s, ok := v.(string)
				if !ok || seen[s] || strings.Contains(s, "*") {
					return nil, false
				}
				seen[s] = true
				result = append(result, s)
			}
			return result, true
		}
		groups, g := stringsOf("apiGroups", true)
		resources, r := stringsOf("resources", true)
		verbs, v := stringsOf("verbs", true)
		names, n := stringsOf("resourceNames", false)
		if !g || !r || !v || !n {
			return errors.New("invalid access rule lists")
		}
		for _, name := range names {
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/%") {
				return errors.New("invalid access resource name")
			}
		}
		for _, verb := range verbs {
			if verb != "get" && verb != "list" && verb != "watch" {
				return errors.New("access grants must be read-only")
			}
			if len(names) > 0 && verb != "get" {
				return errors.New("named access must be get-only")
			}
		}
		for _, group := range groups {
			for _, resource := range resources {
				clusterResource, supported := accessReadResources[group][resource]
				if !supported || (clusterResource && !cluster) {
					return errors.New("unsupported access resource/scope")
				}
				if group == "apiextensions.k8s.io" && len(names) == 0 {
					return errors.New("CRD access must be named")
				}
			}
		}
	}
	return nil
}

func validateAccessObjects(objects []kubeObject, namespace string) error {
	accounts := map[string]bool{}
	roles := map[string]bool{}
	bound := map[string]bool{}
	used := map[string]bool{}
	for _, object := range objects {
		r := reference(object)
		switch r.Kind {
		case "ServiceAccount":
			if !accessIdentity.MatchString(r.Name) || object["automountServiceAccountToken"] != false {
				return errors.New("generated access account requires a dedicated name and token default false")
			}
			if object["secrets"] != nil || object["imagePullSecrets"] != nil {
				return errors.New("generated access accounts cannot reference Secrets")
			}
			accounts[r.Name] = true
		case "Role", "ClusterRole":
			scope := "namespace"
			if r.Kind == "ClusterRole" {
				scope = "cluster"
			}
			base := strings.TrimSuffix(r.Name, "-"+scope)
			if !accessIdentity.MatchString(base) || r.Name != base+"-"+scope {
				return errors.New("invalid generated access role name")
			}
			if err := validateAccessRules(object, r.Kind == "ClusterRole"); err != nil {
				return err
			}
			roles[r.Kind+"/"+r.Name] = true
		}
	}
	for _, object := range objects {
		r := reference(object)
		if r.Kind == "RoleBinding" || r.Kind == "ClusterRoleBinding" {
			var binding struct {
				RoleRef  struct{ APIGroup, Kind, Name string }
				Subjects []struct{ Kind, Name, Namespace, APIGroup string }
			}
			data, _ := json.Marshal(object)
			if json.Unmarshal(data, &binding) != nil {
				return errors.New("invalid access binding")
			}
			kind := "Role"
			scope := "namespace"
			if r.Kind == "ClusterRoleBinding" {
				kind = "ClusterRole"
				scope = "cluster"
			}
			name := strings.TrimSuffix(r.Name, "-"+scope)
			if !accounts[name] || r.Name != name+"-"+scope || binding.RoleRef.APIGroup != "rbac.authorization.k8s.io" ||
				binding.RoleRef.Kind != kind || binding.RoleRef.Name != r.Name || !roles[kind+"/"+r.Name] || len(binding.Subjects) != 1 {
				return errors.New("binding must connect a generated role to its dedicated stack account")
			}
			s := binding.Subjects[0]
			if s.Kind != "ServiceAccount" || s.Name != name || s.Namespace != namespace || s.APIGroup != "" {
				return errors.New("invalid access binding subject")
			}
			bound[kind+"/"+r.Name] = true
		}
		if r.workload() {
			spec, _ := object["spec"].(map[string]any)
			template, _ := spec["template"].(map[string]any)
			pod, _ := template["spec"].(map[string]any)
			if name, _ := pod["serviceAccountName"].(string); name != "" {
				if !accounts[name] {
					return errors.New("workload account must be generated by this stack")
				}
				if inits, ok := pod["initContainers"].([]any); ok && len(inits) > 0 {
					return errors.New("access identities with initializers are unsupported")
				}
				used[name] = true
			}
		}
	}
	for name := range accounts {
		if !used[name] {
			return errors.New("unused generated access account")
		}
		if !bound["Role/"+name+"-namespace"] && !bound["ClusterRole/"+name+"-cluster"] {
			return errors.New("generated access account requires a bound role")
		}
	}
	for name := range roles {
		if !bound[name] {
			return errors.New("unbound generated access role")
		}
	}
	return nil
}
