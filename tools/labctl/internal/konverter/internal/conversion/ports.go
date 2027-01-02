package conversion

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func publishedService(name, namespace string, selector map[string]string, ports []types.ServicePortConfig, used map[string]bool, mode string) (*corev1.Service, error) {
	service := &corev1.Service{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      serviceResourceName(name),
			Namespace: namespace,
			Labels:    labels(namespace, kubeName(name)),
		},
		Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: selector},
	}
	minimum, maximum := int64(30000), int64(32767)
	if mode == "loadbalancer" {
		service.Spec.Type = corev1.ServiceTypeLoadBalancer
		minimum, maximum = 1, 65535
	}
	for _, port := range ports {
		protocol := port.Protocol
		if protocol == "" {
			protocol = "tcp"
		}
		if protocol != "tcp" && protocol != "udp" {
			return nil, fmt.Errorf("service %s: only TCP/UDP published mappings are supported", name)
		}
		if port.HostIP != "" || (port.Mode != "" && port.Mode != "ingress") || port.AppProtocol != "" {
			return nil, fmt.Errorf("service %s: host IP, host publish mode and app_protocol cannot be translated to a published Service", name)
		}
		published := port.Published
		if published == "" && mode == "loadbalancer" {
			return nil, fmt.Errorf("service %s: LoadBalancer publishing requires an explicit published port; dynamic allocation is unsupported", name)
		}
		if published == "" {
			published = strconv.FormatUint(uint64(port.Target), 10)
		}
		publishedPort, err := strconv.ParseInt(published, 10, 32)
		if err != nil || publishedPort < minimum || publishedPort > maximum || port.Target < 1 || port.Target > 65535 {
			return nil, fmt.Errorf("service %s: published ports must be %d..%d and target ports 1..65535", name, minimum, maximum)
		}
		key := fmt.Sprintf("%s-%d", protocol, publishedPort)
		if used[key] {
			return nil, fmt.Errorf("service %s: duplicate published %s port %d in this project", name, protocol, publishedPort)
		}
		used[key] = true
		translated := corev1.ServicePort{
			Name:       key,
			Protocol:   corev1.Protocol(strings.ToUpper(protocol)),
			Port:       int32(publishedPort),
			TargetPort: intstr.FromInt32(int32(port.Target)),
		}
		if mode == "nodeport" {
			translated.NodePort = int32(publishedPort)
		}
		service.Spec.Ports = append(service.Spec.Ports, translated)
	}
	return service, nil
}
