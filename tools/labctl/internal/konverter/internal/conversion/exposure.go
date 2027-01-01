package conversion

import (
	"fmt"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

// Only exposure identities are shared across services; workload construction
// does not need this collision state.
type exposureNames struct {
	services       map[string]bool
	routes         map[string]bool
	publishedPorts map[string]bool
}

func buildServiceExposure(name string, service types.ServiceConfig, deployment *appsv1.Deployment, domain string, networkMember bool, options Options, publishMode string, used exposureNames) (Result, error) {
	var result Result
	path := "services." + name
	namespace := deployment.Namespace
	resourceName := deployment.Name
	selectors := deployment.Spec.Selector.MatchLabels
	connections, routingLabels, err := extractConnections(name, withoutWorkloadOptInLabels(service.Labels))
	if err != nil {
		return Result{}, err
	}
	if len(connections) > 0 && networkMode(options) != "cilium" {
		return Result{}, diagnostic.Diagnostic{Code: "unsupported", Path: path + ".labels", Message: "connection labels require network-policy=cilium; network grants are never silently omitted"}
	}
	for _, connection := range connections {
		if connection.namespace == namespace {
			return Result{}, diagnostic.Diagnostic{Code: "invalid-connection", Path: path + ".labels", Message: "connection service must select another namespace; same-namespace networking is configured separately"}
		}
		result.Objects = append(result.Objects, connectionPolicy(namespace, name, connection))
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".labels", Message: fmt.Sprintf("caller-owned connection writes an ingress policy in external namespace %s; grants are additive and may initiate ingress isolation on an unisolated destination; destination workload/ports, Service, DNS, credentials and any existing egress restrictions must be verified separately", connection.namespace)})
	}
	if strings.EqualFold(service.Labels[projectinput.DisableTraefikLabel], "true") {
		routingLabels = withoutTraefikLabels(routingLabels)
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{
			Code: "explicit-omission", Path: path + ".x-kubernetes.disableTraefik",
			Message: "Docker Traefik labels are omitted from the Kubernetes projection; configure and verify host/direct access separately",
		})
	}
	discoveryLabels := routingLabels
	if strings.EqualFold(service.Labels[projectinput.DisableHomepageDiscoveryLabel], "true") {
		discoveryLabels = withoutHomepageLabels(discoveryLabels)
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{
			Code: "explicit-omission", Path: path + ".x-kubernetes.disableHomepageDiscovery",
			Message: "Homepage labels are omitted from Kubernetes discovery; preserve any required dashboard entry separately",
		})
	}
	if options.HomepageDiscovery {
		routingLabels = withoutHomepageLabels(routingLabels)
	}
	routes, diagnostics, err := traefikRoutes(name, routingLabels, domain, options.AllowUnsupported)
	if err != nil {
		return Result{}, err
	}
	if host, protected := options.RequireForwardAuth[name]; protected {
		if len(routes) != 1 || routes[0].rule != "Host(`"+host+"`)" || routes[0].priority >= 100 ||
			!slices.Equal(routes[0].entryPoints, []string{"websecure"}) ||
			!slices.Equal(routes[0].middlewares, []middlewareRef{{Name: "localaccess-authentik@file"}}) ||
			service.NetworkMode != "" || len(service.Ports) != 0 {
			return Result{}, fmt.Errorf("requireForwardAuth needs one matching websecure localaccess-authentik route below callback priority and no direct ports")
		}
		if routes[0].tls == nil {
			routes[0].tls = &routeTLS{}
		}
	}
	result.Diagnostics = append(result.Diagnostics, diagnostics...)
	discoveryRoute := -1
	var discoveryAnnotations map[string]string
	if options.HomepageDiscovery {
		var discoveryDiagnostics []diagnostic.Diagnostic
		discoveryRoute, discoveryAnnotations, discoveryDiagnostics, err = homepageAnnotations(name, discoveryLabels, routes, selectors)
		if err != nil {
			return Result{}, err
		}
		result.Diagnostics = append(result.Diagnostics, discoveryDiagnostics...)
	}
	var exposed *corev1.Service
	if len(service.Expose) > 0 {
		var err error
		exposed, err = internalService(name, namespace, selectors, service.Expose)
		if err != nil {
			return Result{}, err
		}
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".expose", Message: "explicit expose ports generate a ClusterIP Service/DNS name; Docker network DNS and unrestricted container connectivity are not reproduced"})
	}
	if len(routes) != 0 {
		if len(service.Ports) > 0 && publishMode == "nodeport" {
			for _, port := range service.Ports {
				if port.Protocol != "" && port.Protocol != "tcp" {
					return Result{}, fmt.Errorf("service %s: non-TCP published ports cannot be replaced by HTTP Traefik routing", name)
				}
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".ports", Message: "Traefik routing takes precedence over port publishing; no NodePort is generated for this service"})
		}
		serviceObject, routeObjects := traefikObjects(resourceName, name, namespace, selectors, routes)
		if discoveryRoute >= 0 {
			routeObjects[discoveryRoute].Annotations = discoveryAnnotations
		}
		if exposed != nil {
			for _, port := range exposed.Spec.Ports {
				if !slices.ContainsFunc(serviceObject.Spec.Ports, func(existing corev1.ServicePort) bool {
					return existing.Port == port.Port && existing.Protocol == port.Protocol
				}) {
					serviceObject.Spec.Ports = append(serviceObject.Spec.Ports, port)
				}
			}
		}
		if used.services[serviceObject.Name] {
			return Result{}, diagnostic.Diagnostic{Code: "name-collision", Path: path + ".labels", Message: "generated Service name collides; rename one of the services"}
		}
		used.services[serviceObject.Name] = true
		result.Objects = append(result.Objects, serviceObject)
		for _, route := range routeObjects {
			if used.routes[route.Name] {
				return Result{}, diagnostic.Diagnostic{Code: "name-collision", Path: path + ".labels", Message: "generated IngressRoute name collides; rename the service/router"}
			}
			used.routes[route.Name] = true
			result.Objects = append(result.Objects, route)
		}
		if options.TraefikNamespace != "" {
			if service.NetworkMode == "host" {
				return Result{}, diagnostic.Diagnostic{Code: "unsupported", Path: path + ".network_mode", Message: "host-networked routing cannot use ordinary Cilium Pod ingress grants; configure host/controller reachability separately rather than inferring Pod isolation"}
			}
			if !networkMember {
				return Result{}, diagnostic.Diagnostic{Code: "unsupported", Path: path + ".networks", Message: "Traefik ingress grants require explicit network membership; adding a policy to an otherwise unisolated workload would introduce new ingress isolation"}
			}
			result.Objects = append(result.Objects, traefikIngressPolicy(resourceName, namespace, selectors, routes, options))
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".labels", Message: "explicit Traefik ingress trust permits only matching controller Pods in the declared namespace to the routed backend TCP ports; existing same-network/cluster allows remain additive; controller identity, client IP, middleware and TLS require live validation"})
		}
	}
	if len(service.Ports) > 0 && (len(routes) == 0 || publishMode == "loadbalancer") {
		published, err := publishedService(name, namespace, selectors, service.Ports, used.publishedPorts, publishMode)
		if err != nil {
			return Result{}, err
		}
		if exposed != nil || len(routes) > 0 {
			// Reserve the base DNS name for internal container ports.
			published.Name = serviceResourceName(name + "-published")
		}
		if used.services[published.Name] {
			return Result{}, fmt.Errorf("generated Service name collision for %s", name)
		}
		used.services[published.Name] = true
		publication := buildPublishedExposure(name, published, len(routes) > 0, options.LoadBalancer)
		result.Objects = append(result.Objects, publication.Objects...)
		result.Diagnostics = append(result.Diagnostics, publication.Diagnostics...)
	}
	if len(routes) == 0 && exposed != nil {
		if used.services[exposed.Name] {
			return Result{}, fmt.Errorf("generated Service name collision for %s", name)
		}
		used.services[exposed.Name] = true
		result.Objects = append(result.Objects, exposed)
	}
	return result, nil
}

func buildPublishedExposure(name string, service *corev1.Service, routed bool, options LoadBalancerOptions) Result {
	var result Result
	path := "services." + name
	result.Objects = append(result.Objects, service)
	if service.Spec.Type != corev1.ServiceTypeLoadBalancer {
		return result
	}
	if options.ExternalTrafficPolicy != nil {
		service.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicy(*options.ExternalTrafficPolicy)
		if service.Spec.ExternalTrafficPolicy == corev1.ServiceExternalTrafficPolicyLocal {
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "availability", Path: path + ".ports", Message: "explicit Local external traffic policy limits external forwarding to ready backends on the receiving node; traffic can fail on nodes without local endpoints; source-IP preservation depends on the actual LoadBalancer/NAT path and grants no ingress permission"})
		}
	}
	result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "external-dependency", Path: path + ".ports", Message: "published ports require an existing LoadBalancer implementation; K3s ServiceLB needs available host ports on eligible nodes; controller availability, host-port conflicts, external reachability and effective network-policy access remain unverified; no controller or node labels are configured; ingress grants require explicit loadBalancer.allowedCIDR"})
	if options.AllowedCIDR != nil {
		result.Objects = append(result.Objects, loadBalancerIngressPolicy(name, service.Namespace, service, *options.AllowedCIDR))
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".ports", Message: "explicit loadBalancer.allowedCIDR permits that CIDR only to this workload's published backend TCP/UDP ports; grants are additive, can introduce ingress isolation, and do not revoke existing access or grant expose-only ports; source NAT, node identities and actual Cilium enforcement require live validation; no egress or host firewall rule is generated"})
	}
	if routed {
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".ports", Message: "explicit LoadBalancer publications coexist with Traefik routes; direct connections bypass Traefik authentication, middleware and TLS termination; application TLS and existing network policies apply"})
	}
	return result
}

func withoutTraefikLabels(labels types.Labels) types.Labels {
	remaining := types.Labels{}
	for key, value := range labels {
		if !strings.HasPrefix(strings.ToLower(key), "traefik.") {
			remaining[key] = value
		}
	}
	return remaining
}
