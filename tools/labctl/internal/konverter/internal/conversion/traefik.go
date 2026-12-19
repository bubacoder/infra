package conversion

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

type traefikRoute struct {
	name        string
	rule        string
	entryPoints []string
	middlewares []middlewareRef
	priority    int32
	tls         *routeTLS
	port        int32
	scheme      string
	transport   string
}

func traefikRoutes(service string, labels types.Labels, domain string, allowUnsupported bool) ([]traefikRoute, []diagnostic.Diagnostic, error) {
	path := "services." + service + ".labels"
	invalid := func(message string) error {
		return diagnostic.Diagnostic{Code: "invalid-traefik", Path: path, Message: message}
	}
	canonical := map[string]string{}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	routers := map[string]map[string]string{}
	backends := map[string]map[string]string{}
	var diagnostics []diagnostic.Diagnostic
	var hasHomepage bool
	var hasApp bool
	for _, original := range keys {
		key := strings.ToLower(original)
		if strings.HasPrefix(key, "homepage.") {
			hasHomepage = true
			continue
		}
		if strings.HasPrefix(key, "app.") {
			hasApp = true
			continue
		}
		if _, exists := canonical[key]; exists {
			return nil, nil, invalid("duplicate case-insensitive Traefik label: " + key)
		}
		canonical[key] = labels[original]
		if key == "traefik.docker.network" {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "untranslated-metadata", Path: path + "." + original, Message: "Docker-provider backend network selector omitted: Kubernetes IngressRoutes reference generated Services; Compose network membership is handled separately; controller access still requires explicit ingress trust or existing policies; no network attachment, DNS rewrite or access grant is inferred"})
			continue
		}
		if key == "com.centurylinklabs.watchtower.enable" {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "untranslated-metadata", Path: path + "." + original, Message: "Docker Watchtower update selection omitted; no Kubernetes image update policy is inferred"})
			continue
		}
		if key == "traefik.enable" {
			continue
		}
		var target map[string]map[string]string
		var suffix string
		switch {
		case strings.HasPrefix(key, "traefik.http.routers."):
			target = routers
			suffix = strings.TrimPrefix(key, "traefik.http.routers.")
		case strings.HasPrefix(key, "traefik.http.services."):
			target = backends
			suffix = strings.TrimPrefix(key, "traefik.http.services.")
		default:
			if allowUnsupported && !strings.HasPrefix(key, "traefik.") {
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: path + "." + original, Message: "explicit --allow-unsupported: non-Traefik provider label omitted"})
				continue
			}
			return nil, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path + "." + original, Message: "label is not translated; supported labels are the documented Traefik HTTP subset and explicitly ignored homepage.* metadata"}
		}
		name, field, ok := strings.Cut(suffix, ".")
		if !ok || name == "" {
			return nil, nil, invalid("malformed Traefik label: " + key)
		}
		if strings.HasPrefix(key, "traefik.http.routers.") {
			switch field {
			case "rule", "middlewares", "entrypoints", "service", "priority", "tls", "tls.certresolver":
			default:
				return nil, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path + "." + original, Message: "router setting is not translated"}
			}
		} else if field != "loadbalancer.server.port" && field != "loadbalancer.server.scheme" && field != "loadbalancer.serverstransport" {
			return nil, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path + "." + original, Message: "backend setting is not translated"}
		}
		if target[name] == nil {
			target[name] = map[string]string{}
		}
		target[name][field] = labels[original]
	}
	if hasHomepage {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "untranslated-metadata", Path: path, Message: "homepage.* labels are not translated unless homepageDiscovery is enabled in converter configuration"})
	}
	if hasApp {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "untranslated-metadata", Path: path, Message: "app.* labels are not translated into discovery resources or container settings"})
	}
	enabled, present := canonical["traefik.enable"]
	if !present {
		if len(routers)+len(backends) != 0 {
			return nil, nil, invalid("set traefik.enable=true or false explicitly when supplying routing labels")
		}
		return nil, diagnostics, nil
	}
	switch strings.ToLower(strings.TrimSpace(enabled)) {
	case "false":
		return nil, diagnostics, nil
	case "true":
	default:
		return nil, nil, invalid("traefik.enable must be true or false")
	}
	if len(backends) == 0 {
		return nil, nil, invalid("provide at least one traefik.http.services.<name>.loadbalancer.server.port backend")
	}
	type endpoint struct {
		port      int32
		scheme    string
		transport string
	}
	endpoints := map[string]endpoint{}
	var singleBackend string
	for _, backendName := range sortedStrings(backends) {
		backend := backends[backendName]
		port, err := strconv.ParseInt(strings.TrimSpace(backend["loadbalancer.server.port"]), 10, 32)
		if err != nil || port < 1 || port > 65535 {
			return nil, nil, invalid("backend server.port must be an integer in 1..65535")
		}
		scheme := "http" // Preserve Docker's default, including port 443.
		if value, exists := backend["loadbalancer.server.scheme"]; exists {
			switch value {
			case "http", "https", "h2c":
				scheme = value
			default:
				return nil, nil, invalid("backend server.scheme must be http, https, or h2c")
			}
		}
		transport := ""
		if value, exists := backend["loadbalancer.serverstransport"]; exists {
			if !validServersTransport(value) {
				return nil, nil, invalid("serversTransport must reference an existing same-namespace ServersTransport name or name@file; other providers and cross-namespace references are unsupported")
			}
			transport = value
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "external-dependency", Path: path, Message: "explicit servers transport reference requires an existing same-namespace ServersTransport CRD or controller file-provider transport; bootstrap owns definitions, provider permissions and TLS policy; no transport is created or TLS verification disabled by conversion"})
		}
		endpoints[backendName] = endpoint{port: int32(port), scheme: scheme, transport: transport}
		singleBackend = backendName
	}
	if len(routers) == 0 {
		if len(backends) > 1 {
			return nil, nil, invalid("multiple backends require explicit routers with router.service selection")
		}
		routers[service] = map[string]string{}
	}
	diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "external-dependency", Path: path, Message: "requires the Traefik CRD provider and configured entrypoints; websecure is the default, and TLS/certificates follow explicit router labels or the entrypoint's existing defaults"})
	names := make([]string, 0, len(routers))
	for name := range routers {
		names = append(names, name)
	}
	sort.Strings(names)
	var result []traefikRoute
	for _, name := range names {
		fields := routers[name]
		selected, explicit := fields["service"]
		if !explicit {
			if len(backends) > 1 {
				return nil, nil, invalid("each router must explicitly select router.service when multiple backends are declared")
			}
			selected = singleBackend
		}
		backend, exists := endpoints[strings.ToLower(selected)]
		if !exists {
			return nil, nil, invalid("router.service must reference a declared backend, not another provider or service")
		}
		route := traefikRoute{name: name, port: backend.port, scheme: backend.scheme, transport: backend.transport, entryPoints: []string{"websecure"}}
		if rule, ok := fields["rule"]; ok {
			route.rule = strings.TrimSpace(rule)
			if err := validateHostRule(route.rule); err != nil {
				return nil, nil, invalid(err.Error())
			}
		} else {
			host := service + "." + domain
			if domain == "" || len(validation.IsDNS1123Subdomain(host)) != 0 {
				return nil, nil, invalid("router has no rule; supply --env MYDOMAIN=example.com for Host(`<service>.<MYDOMAIN>`), or set an explicit router.rule")
			}
			route.rule = "Host(`" + host + "`)"
		}
		if value, ok := fields["entrypoints"]; ok {
			var err error
			route.entryPoints, err = splitNonEmpty(value)
			if err != nil {
				return nil, nil, invalid("entrypoints must be a non-empty comma-separated list")
			}
		}
		if value, ok := fields["middlewares"]; ok {
			middlewares, err := splitNonEmpty(value)
			if err != nil {
				return nil, nil, invalid("middlewares must be a non-empty comma-separated list")
			}
			for _, middleware := range middlewares {
				if !validMiddleware(middleware) {
					return nil, nil, invalid("middlewares must reference existing same-namespace Kubernetes Middleware names or name@file; migrate Docker-defined middleware before conversion")
				}
				route.middlewares = append(route.middlewares, middlewareRef{Name: middleware})
			}
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "external-dependency", Path: path, Message: "referenced Middleware CRDs or @file middleware must already exist in Traefik; existence is not checked"})
		}
		if value, ok := fields["priority"]; ok {
			priority, err := strconv.ParseInt(value, 10, 32)
			if err != nil || priority < 0 {
				return nil, nil, invalid("router.priority must be an integer in 0..2147483647")
			}
			route.priority = int32(priority)
		}
		if value, ok := fields["tls"]; ok {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "true":
				route.tls = &routeTLS{}
			case "false":
			default:
				return nil, nil, invalid("router.tls must be true or false")
			}
		}
		if value, ok := fields["tls.certresolver"]; ok {
			if strings.TrimSpace(value) == "" || strings.EqualFold(strings.TrimSpace(fields["tls"]), "false") {
				return nil, nil, invalid("tls.certresolver must be non-empty and cannot be combined with tls=false")
			}
			if route.tls == nil {
				route.tls = &routeTLS{}
			}
			route.tls.CertResolver = value
		}
		result = append(result, route)
	}
	// Legacy Traefik names dynamic services by Kubernetes Service and port only.
	// Conflicting options would overwrite one another even on different routers.
	byPort := map[int32]traefikRoute{}
	for _, route := range result {
		if existing, ok := byPort[route.port]; ok && (existing.scheme != route.scheme || existing.transport != route.transport) {
			return nil, nil, invalid("routers sharing a backend TCP port must use identical schemes and servers transports; legacy Traefik service naming cannot preserve conflicting options")
		}
		byPort[route.port] = route
	}
	return result, diagnostics, nil
}

var hostMatcher = regexp.MustCompile("\\bHost\\(([^)]*)\\)")
var fileMiddleware = regexp.MustCompile(`^[A-Za-z0-9_.-]+@file$`)

func validateHostRule(rule string) error {
	if rule == "" {
		return fmt.Errorf("router.rule must not be empty")
	}
	// Catch empty/unresolved Host values without importing a Traefik rule engine.
	// Other expression syntax is passed through for Traefik to validate.
	for _, match := range hostMatcher.FindAllStringSubmatch(rule, -1) {
		for _, argument := range strings.Split(match[1], ",") {
			host, err := strconv.Unquote(strings.TrimSpace(argument))
			if err != nil || len(validation.IsDNS1123Subdomain(strings.ToLower(host))) != 0 {
				return fmt.Errorf("router.rule Host arguments must be quoted valid hostnames; supply missing interpolation inputs with --env")
			}
		}
	}
	return nil
}

func validMiddleware(name string) bool {
	return fileMiddleware.MatchString(name) || len(validation.IsDNS1123Subdomain(name)) == 0
}

func validServersTransport(name string) bool {
	return name != "" && (fileMiddleware.MatchString(name) || len(validation.IsDNS1123Subdomain(name)) == 0)
}

func splitNonEmpty(value string) ([]string, error) {
	parts := strings.Split(value, ",")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
		if parts[i] == "" {
			return nil, fmt.Errorf("empty list item")
		}
	}
	return parts, nil
}

func traefikObjects(resourceName, originalName, namespace string, selector map[string]string, routes []traefikRoute) (*corev1.Service, []*ingressRoute) {
	serviceName := resourceName
	// Service names must start with a letter on clusters without the optional
	// RelaxedServiceNameValidation feature, unlike Deployment/container names.
	if resourceName[0] >= '0' && resourceName[0] <= '9' {
		serviceName = kubeName("svc-" + originalName)
	}
	service := &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: serviceName, Namespace: namespace, Labels: labels(namespace, resourceName)},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: selector},
	}
	ports := routedTCPPorts(routes)
	for _, port := range ports {
		name := "http"
		if len(ports) > 1 {
			name = "http-" + strconv.Itoa(int(port))
		}
		service.Spec.Ports = append(service.Spec.Ports, corev1.ServicePort{Name: name, Port: port, TargetPort: intstr.FromInt32(port), Protocol: corev1.ProtocolTCP})
	}
	var objects []*ingressRoute
	for _, route := range routes {
		identity := originalName + "-ingress"
		if len(routes) > 1 {
			identity = originalName + "-" + route.name + "-ingress"
		}
		objects = append(objects, &ingressRoute{
			TypeMeta:   metav1.TypeMeta{APIVersion: "traefik.io/v1alpha1", Kind: "IngressRoute"},
			ObjectMeta: metav1.ObjectMeta{Name: kubeName(identity), Namespace: namespace, Labels: labels(namespace, resourceName)},
			Spec:       ingressRouteSpec{EntryPoints: route.entryPoints, TLS: route.tls, Routes: []httpRoute{{Kind: "Rule", Match: route.rule, Priority: route.priority, Middlewares: route.middlewares, Services: []routeService{{Name: serviceName, Port: route.port, Scheme: route.scheme, ServersTransport: route.transport}}}}},
		})
	}
	return service, objects
}

// Only routed ports are exposed: unused declared backends get no Service port
// or controller grant. Several routers/schemes sharing a port need one TCP port.
func routedTCPPorts(routes []traefikRoute) []int32 {
	seen := map[int32]bool{}
	var ports []int32
	for _, route := range routes {
		if !seen[route.port] {
			ports = append(ports, route.port)
			seen[route.port] = true
		}
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
	return ports
}
