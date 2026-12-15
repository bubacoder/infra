package conversion

import (
	"fmt"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func networkMode(options Options) string {
	if options.NetworkPolicy != "" {
		return options.NetworkPolicy
	}
	if options.AllowPodNetworking {
		return "none"
	}
	return "reject"
}

type networkPlan struct {
	Labels      map[string]map[string]string
	Objects     []runtime.Object
	Diagnostics []diagnostic.Diagnostic
}

func buildNetworkPlan(project *types.Project, options Options, namespace string, dependencies dependencyPlan) (networkPlan, error) {
	plan := networkPlan{Labels: map[string]map[string]string{}}
	if networkMode(options) != "cilium" {
		return plan, nil
	}
	membership := map[string][]string{}
	used := map[string]bool{}
	for _, name := range project.ServiceNames() {
		if project.Services[name].NetworkMode == "host" {
			continue // Host endpoints do not inherit ordinary Pod membership policies.
		}
		if project.Services[name].NetworkMode == "none" {
			plan.Diagnostics = append(plan.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "services." + name + ".network_mode", Message: "network_mode none uses Cilium ingress/egress deny-all for the entire Pod, including initializers; Pod interfaces and loopback remain, unlike Docker none; DNS and application network access are denied; Cilium must already enforce deny policies, and node/host exceptions, policy-install timing and privileged bypass require independent validation"})
			if !dependencies.Selected[name] {
				plan.Objects = append(plan.Objects, networkNonePolicy(namespace, name))
			}
			continue
		}
		if options.Input != nil && options.Input.Networks != nil {
			membership[name] = options.Input.Networks[name]
		} else {
			for _, network := range sortedStrings(project.Services[name].Networks) {
				if network != "default" {
					membership[name] = append(membership[name], network)
				}
			}
		}
		for _, network := range membership[name] {
			used[network] = true
		}
	}
	labelNames := map[string]string{}
	policyNames := map[string]string{}
	for _, name := range sortedStrings(used) {
		part := kubeName(name)
		if len(part) > 55 {
			part = hashedName(name, name, 55)
		}
		labelNames[name] = part
		policyNames[name] = kubeName("network-" + name + "-" + namespace)
	}
	allocatedLabels := allocateNamesWithLimit(labelNames, 55)
	allocatedPolicies := allocateNames(policyNames)
	for _, name := range project.ServiceNames() {
		plan.Labels[name] = map[string]string{}
		for _, network := range membership[name] {
			plan.Labels[name]["network."+allocatedLabels[network]] = "true"
		}
	}
	for _, network := range sortedStrings(used) {
		key := "network." + allocatedLabels[network]
		policy := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy", "metadata": map[string]any{"name": allocatedPolicies[network], "namespace": namespace, "labels": map[string]any{"app.kubernetes.io/managed-by": "konverter"}}, "spec": map[string]any{"description": fmt.Sprintf("Ingress membership for Compose network %s", network), "endpointSelector": map[string]any{"matchLabels": map[string]any{key: "true"}}, "ingress": []any{map[string]any{"fromEndpoints": []any{map[string]any{"matchLabels": map[string]any{key: "true", "k8s:io.kubernetes.pod.namespace": namespace}}}}}}}}
		plan.Objects = append(plan.Objects, policy)
	}
	if len(used) > 0 {
		plan.Diagnostics = append(plan.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "networks", Message: "Cilium is required; policies allow same-network ingress within this namespace, not Docker DNS or cross-namespace external-network connectivity; egress is not restricted. Additional policy may be needed for Traefik in another namespace"})
	}
	return plan, nil
}
