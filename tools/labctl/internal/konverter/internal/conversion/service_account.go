package conversion

import (
	"path"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	corev1 "k8s.io/api/core/v1"
)

func validateServiceAccountMounts(name string, pod corev1.PodSpec) error {
	containers := append([]corev1.Container{}, pod.Containers...)
	containers = append(containers, pod.InitContainers...)
	for _, container := range containers {
		for _, mount := range container.VolumeMounts {
			target := path.Clean(mount.MountPath)
			// /run is the common image symlink target of /var/run. Arbitrary
			// image symlinks remain outside offline validation's knowledge.
			for _, tokenPath := range []string{"/var/run/secrets/kubernetes.io/serviceaccount", "/run/secrets/kubernetes.io/serviceaccount"} {
				ancestor := target == "/" || strings.HasPrefix(tokenPath, target+"/")
				if target == tokenPath || strings.HasPrefix(target, tokenPath+"/") || (mount.ReadOnly && ancestor) {
					return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".volumes", Message: "mount conflicts with automatic service-account token projection; remove the overlap or disable token mounting; initializer mounts share this Pod setting"}
				}
			}
		}
	}
	return nil
}
