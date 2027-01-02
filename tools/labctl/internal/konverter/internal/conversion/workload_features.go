package conversion

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

func validateSecretMappings(project *types.Project, mappings map[string]projectinput.SecretReference) error {
	for name := range mappings {
		if _, exists := project.Secrets[name]; !exists {
			return fmt.Errorf("secret mapping %s does not match a declared Compose secret", name)
		}
	}
	for _, name := range sortedStrings(project.Secrets) {
		ref, ok := mappings[name]
		if !ok || len(validation.IsDNS1123Subdomain(ref.Name)) != 0 || ref.Key == "" || len(validation.IsConfigMapKey(ref.Key)) != 0 {
			return fmt.Errorf("secret %s requires explicit --secret-map COMPOSE=SECRET/KEY with valid Kubernetes name/key; sources are never read", name)
		}
	}
	return nil
}

// Add a private per-container volume without colliding with existing pod names.
func appendPrivateVolume(service string, volumes *[]corev1.Volume, mounts *[]corev1.VolumeMount, desired string, volume corev1.Volume, mount corev1.VolumeMount) error {
	for _, existing := range *mounts {
		if existing.MountPath == mount.MountPath {
			return fmt.Errorf("service %s: generated mount conflicts at %s", service, mount.MountPath)
		}
	}
	used := map[string]bool{}
	for _, existing := range *volumes {
		used[existing.Name] = true
	}
	name := kubeName(desired)
	for i := 0; used[name]; i++ {
		name = hashedName(desired, fmt.Sprintf("%s:%s:%d", service, desired, i), 63)
	}
	volume.Name = name
	mount.Name = name
	*volumes = append(*volumes, volume)
	*mounts = append(*mounts, mount)
	return nil
}

func extraStorage(service types.ServiceConfig, name string, mappings map[string]projectinput.SecretReference, volumes *[]corev1.Volume, mounts *[]corev1.VolumeMount) error {
	if service.ShmSize < 0 {
		return fmt.Errorf("service %s: shm_size must be positive", name)
	}
	if service.ShmSize > 0 {
		size := resource.NewQuantity(int64(service.ShmSize), resource.BinarySI)
		if err := appendPrivateVolume(name, volumes, mounts, "konverter-shm", corev1.Volume{VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: size}}}, corev1.VolumeMount{MountPath: "/dev/shm"}); err != nil {
			return err
		}
	}
	for index, secret := range service.Secrets {
		ref, ok := mappings[secret.Source]
		if !ok {
			return fmt.Errorf("service %s: secret %s has no explicit Kubernetes mapping", name, secret.Source)
		}
		if secret.UID != "" || secret.GID != "" {
			return fmt.Errorf("service %s: secret UID/GID ownership cannot be preserved by Kubernetes Secret volumes", name)
		}
		target := secret.Target
		if target == "" {
			target = secret.Source
		}
		if !strings.HasPrefix(target, "/") {
			target = "/run/secrets/" + target
		}
		if path.Clean(target) != target || target == "/" {
			return fmt.Errorf("service %s: secret target must be a clean file path", name)
		}
		mode := int32(0444)
		if secret.Mode != nil {
			if *secret.Mode < 0 || *secret.Mode > 0777 {
				return fmt.Errorf("service %s: invalid secret file mode", name)
			}
			mode = int32(*secret.Mode)
		}
		volume := corev1.Volume{VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: ref.Name, Items: []corev1.KeyToPath{{Key: ref.Key, Path: "value"}}, DefaultMode: &mode}}}
		mount := corev1.VolumeMount{MountPath: target, SubPath: "value", ReadOnly: true}
		if err := appendPrivateVolume(name, volumes, mounts, fmt.Sprintf("secret-%s-%d", secret.Source, index), volume, mount); err != nil {
			return err
		}
	}
	return nil
}

func internalService(name, namespace string, selector map[string]string, expose []string) (*corev1.Service, error) {
	object := &corev1.Service{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: metav1.ObjectMeta{Name: serviceResourceName(name), Namespace: namespace, Labels: labels(namespace, kubeName(name))}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: selector}}
	used := map[string]bool{}
	for _, value := range expose {
		port, protocol, hasProtocol := strings.Cut(value, "/")
		if !hasProtocol {
			protocol = "tcp"
		}
		if protocol != "tcp" && protocol != "udp" {
			return nil, fmt.Errorf("service %s: only TCP/UDP expose ports are translated", name)
		}
		n, err := strconv.ParseInt(port, 10, 32)
		key := fmt.Sprintf("%s-%d", protocol, n)
		if err != nil || n < 1 || n > 65535 || used[key] {
			return nil, fmt.Errorf("service %s: expose requires unique protocol/port pairs in 1..65535", name)
		}
		used[key] = true
		object.Spec.Ports = append(object.Spec.Ports, corev1.ServicePort{Name: key, Port: int32(n), TargetPort: intstr.FromInt32(int32(n)), Protocol: corev1.Protocol(strings.ToUpper(protocol))})
	}
	return object, nil
}

func checkLogging(service types.ServiceConfig, name, policy string) error {
	if service.Logging == nil {
		return nil
	}
	if policy != "cluster" {
		return fmt.Errorf("service %s: Docker logging cannot configure kubelet rotation; explicitly choose x-kubernetes.loggingPolicy: cluster", name)
	}
	if service.Logging.Driver != "json-file" {
		return fmt.Errorf("service %s: only json-file logging can be explicitly approximated by cluster logging", name)
	}
	for key := range service.Logging.Options {
		if key != "max-size" && key != "max-file" {
			return fmt.Errorf("service %s: unsupported Docker logging option", name)
		}
	}
	return nil
}
