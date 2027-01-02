package conversion

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

type connectionPort struct {
	number   int
	protocol string
}
type connection struct {
	id        string
	namespace string
	service   string
	ports     []connectionPort
}

var connectionServiceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// Consume reserved labels before passing the remaining labels to Traefik. Never
// let partial conversion silently omit an invalid or unknown network instruction.
func extractConnections(service string, labels types.Labels) ([]connection, types.Labels, error) {
	invalid := func(message string) error {
		return diagnostic.Diagnostic{Code: "invalid-connection", Path: "services." + service + ".labels", Message: message}
	}
	remaining := types.Labels{}
	groups := map[string]map[string]string{}
	seen := map[string]bool{}
	for _, original := range sortedStrings(labels) {
		key := strings.ToLower(original)
		if !strings.HasPrefix(key, "konverter.") {
			remaining[original] = labels[original]
			continue
		}
		if !strings.HasPrefix(key, "konverter.connect.") {
			return nil, nil, invalid("unknown reserved Konverter label")
		}
		id, field, ok := strings.Cut(strings.TrimPrefix(key, "konverter.connect."), ".")
		if !ok || len(validation.IsDNS1123Label(id)) != 0 || (field != "service" && field != "ports") {
			return nil, nil, invalid("connection labels require konverter.connect.<id>.service and .ports; id must be a DNS label")
		}
		if seen[key] {
			return nil, nil, invalid("duplicate case-insensitive connection label")
		}
		seen[key] = true
		if groups[id] == nil {
			groups[id] = map[string]string{}
		}
		groups[id][field] = labels[original]
	}
	var connections []connection
	for _, id := range sortedStrings(groups) {
		fields := groups[id]
		namespace, target, ok := strings.Cut(fields["service"], "/")
		if !ok || len(validation.IsDNS1123Label(namespace)) != 0 || !connectionServiceName.MatchString(target) {
			return nil, nil, invalid("connection service must be an explicit namespace/Compose-service-name; wildcards and provider references are unsupported")
		}
		ports, err := parseConnectionPorts(fields["ports"])
		if err != nil {
			return nil, nil, invalid(err.Error())
		}
		connections = append(connections, connection{id: id, namespace: namespace, service: target, ports: ports})
	}
	return connections, remaining, nil
}

func parseConnectionPorts(value string) ([]connectionPort, error) {
	invalid := func() ([]connectionPort, error) {
		return nil, fmt.Errorf("connection ports require unique comma-separated port/tcp or port/udp pairs in 1..65535; ranges, wildcards and implicit protocols are unsupported")
	}
	var ports []connectionPort
	seen := map[connectionPort]bool{}
	for _, entry := range strings.Split(value, ",") {
		number, protocol, ok := strings.Cut(strings.TrimSpace(entry), "/")
		if !ok || (protocol != "tcp" && protocol != "udp") || number == "" {
			return invalid()
		}
		for _, c := range number {
			if c < '0' || c > '9' {
				return invalid()
			}
		}
		n, err := strconv.Atoi(number)
		if err != nil || n < 1 || n > 65535 {
			return invalid()
		}
		port := connectionPort{n, strings.ToUpper(protocol)}
		if seen[port] {
			return invalid()
		}
		seen[port] = true
		ports = append(ports, port)
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].number != ports[j].number {
			return ports[i].number < ports[j].number
		}
		return ports[i].protocol < ports[j].protocol
	})
	return ports, nil
}

func connectionIngress(sourceNamespace, sourceService string, allowed []connectionPort) map[string]any {
	var ports []any
	for _, port := range allowed {
		ports = append(ports, map[string]any{"port": strconv.Itoa(port.number), "protocol": port.protocol})
	}
	return map[string]any{
		"fromEndpoints": []any{map[string]any{"matchLabels": map[string]any{"k8s:io.kubernetes.pod.namespace": sourceNamespace, "k8s:app.kubernetes.io/name": sourceNamespace, "k8s:app.kubernetes.io/instance": kubeName(sourceService)}}},
		"toPorts":       []any{map[string]any{"ports": ports}},
	}
}

// Keep the policy identity stable across caller and port changes, including
// explicit revocation (an empty caller map). Omission is not a deletion.
func destinationIngress(namespace, service string, expose []string, callers map[string]string) (*unstructured.Unstructured, error) {
	if callers == nil || len(expose) == 0 {
		return nil, fmt.Errorf("ingressFrom requires a caller map and explicit destination expose ports")
	}
	svc, err := internalService(service, namespace, nil, expose)
	if err != nil {
		return nil, err
	}
	available := map[connectionPort]bool{}
	for _, port := range svc.Spec.Ports {
		available[connectionPort{int(port.Port), string(port.Protocol)}] = true
	}
	ingress := []any{}
	for _, caller := range sortedStrings(callers) {
		ns, source, ok := strings.Cut(caller, "/")
		if !ok || ns == namespace || len(validation.IsDNS1123Label(ns)) != 0 || !connectionServiceName.MatchString(source) {
			return nil, fmt.Errorf("ingressFrom requires explicit callers in another namespace using namespace/Compose-service-name")
		}
		ports, err := parseConnectionPorts(callers[caller])
		if err != nil {
			return nil, err
		}
		for _, port := range ports {
			if !available[port] {
				return nil, fmt.Errorf("ingressFrom port and protocol must match destination expose")
			}
		}
		ingress = append(ingress, connectionIngress(ns, source, ports))
	}
	if len(ingress) == 0 {
		// Cilium rejects ingress: [] and can retain the previous allow.
		// Its default-deny rule selects no peers and preserves other grants.
		ingress = []any{map[string]any{}}
	}
	name := hashedName("allow-from-"+service, namespace+"\x00"+service, 63)
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy",
		"metadata": map[string]any{"name": name, "namespace": namespace, "labels": map[string]any{
			"app.kubernetes.io/managed-by": "konverter", "app.kubernetes.io/name": namespace, "app.kubernetes.io/instance": kubeName(service),
		}},
		"spec": map[string]any{
			"description":      "Destination-owned cross-namespace ingress",
			"endpointSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": namespace, "app.kubernetes.io/instance": kubeName(service)}},
			"ingress":          ingress,
		},
	}}, nil
}

func connectionPolicy(sourceNamespace, sourceService string, c connection) *unstructured.Unstructured {
	// Tuple hashing avoids collisions between callers whose hyphen-joined names
	// look identical. Stable caller/id names permit updating a connection in place.
	identity := strings.Join([]string{sourceNamespace, sourceService, c.id}, "\x00")
	name := hashedName("connect-"+sourceNamespace+"-"+sourceService+"-"+c.id, identity, 63)
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy",
		"metadata": map[string]any{"name": name, "namespace": c.namespace, "labels": map[string]any{"app.kubernetes.io/managed-by": "konverter", "app.kubernetes.io/name": sourceNamespace, "app.kubernetes.io/instance": kubeName(sourceService)}},
		"spec": map[string]any{
			"description":      "Explicit caller-owned cross-namespace ingress",
			"endpointSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": c.namespace, "app.kubernetes.io/instance": kubeName(c.service)}},
			"ingress":          []any{connectionIngress(sourceNamespace, sourceService, c.ports)},
		},
	}}
}
