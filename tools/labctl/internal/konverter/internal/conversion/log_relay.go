package conversion

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

const logRelayImage = "fluent/fluent-bit:5.2.1@sha256:8db4e4fc1009fd6dabac7e6a3366ad006ca0c3a140ea938db79044d52964943d"

var relayFilename = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*\.log$`)

func relayConfigMap(namespace, service string) *corev1.ConfigMap {
	name := hashedName("log-relay-"+service, namespace+"\x00"+service, 50)
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels(namespace, kubeName(service))},
	}
}

// buildLogRelay only accepts root mounts of PVCs explicitly declared dedicated.
// The converter cannot inspect the content or permissions of a claim.
func buildLogRelay(namespace, service string, pod *corev1.PodSpec, sources []projectinput.LogFileSource) (*corev1.ConfigMap, error) {
	if len(sources) == 0 || len(sources) > 8 {
		return nil, fmt.Errorf("log relay requires between one and eight file sources")
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		return nil, fmt.Errorf("log relay cannot share a Pod with automatic API token mounting")
	}
	if len(pod.Containers) != 1 || len(pod.InitContainers) != 0 {
		return nil, fmt.Errorf("log relay cannot share a Pod with initializers or other sidecars")
	}
	cm := relayConfigMap(namespace, service)
	name := cm.Name
	stateName := name + "-state"
	configName := name + "-config"
	if len(stateName) > 63 || len(configName) > 63 {
		return nil, fmt.Errorf("generated log relay volume name is too long")
	}
	for _, v := range pod.Volumes {
		if v.Name == stateName || v.Name == configName {
			return nil, fmt.Errorf("generated log relay volume name collision")
		}
	}
	if pod.Containers[0].Name == name {
		return nil, fmt.Errorf("generated log relay container name collision")
	}
	config := "[SERVICE]\n    Flush 1\n    Daemon Off\n    Log_Level warn\n\n"
	mounts := []corev1.VolumeMount{
		{Name: configName, MountPath: "/relay-config", ReadOnly: true},
		{Name: stateName, MountPath: "/relay-state"},
	}
	names := map[string]bool{}
	selectedMounts := map[string]bool{}
	selectedVolumes := map[string]bool{}
	for i, source := range sources {
		if !source.Dedicated || len(validation.IsDNS1123Label(source.Name)) != 0 ||
			names[source.Name] || selectedMounts[source.Mount] || !path.IsAbs(source.Mount) ||
			path.Clean(source.Mount) != source.Mount || source.Mount == "/" ||
			!relayFilename.MatchString(source.Include) {
			return nil, fmt.Errorf("log relay requires unique named dedicated mounts and explicit active filenames")
		}
		names[source.Name] = true
		selectedMounts[source.Mount] = true
		var match *corev1.VolumeMount
		for j := range pod.Containers[0].VolumeMounts {
			m := &pod.Containers[0].VolumeMounts[j]
			if m.MountPath == source.Mount {
				if match != nil {
					return nil, fmt.Errorf("log relay source mount is ambiguous")
				}
				match = m
			}
		}
		if match == nil || match.SubPath != "" || match.SubPathExpr != "" {
			return nil, fmt.Errorf("log relay requires an existing whole-volume mount")
		}
		if selectedVolumes[match.Name] {
			return nil, fmt.Errorf("log relay cannot select the same volume more than once")
		}
		selectedVolumes[match.Name] = true
		var pvc bool
		for _, v := range pod.Volumes {
			if v.Name == match.Name {
				pvc = v.PersistentVolumeClaim != nil
			}
		}
		if !pvc {
			return nil, fmt.Errorf("log relay supports dedicated PVC mounts only")
		}
		target := fmt.Sprintf("/relay-source-%d", i)
		mounts = append(mounts, corev1.VolumeMount{Name: match.Name, MountPath: target, ReadOnly: true})
		config += fmt.Sprintf("[INPUT]\n    Name tail\n    Tag relay.%d\n    Path %s/%s\n    DB /relay-state/%d.db\n    Follow_Symlinks Off\n    Read_from_Head Off\n    Read_Newly_Discovered_Files_From_Head Off\n    Refresh_Interval 5\n    Mem_Buf_Limit 4M\n    Buffer_Max_Size 256k\n    Skip_Long_Lines On\n\n", i, target, source.Include, i)
	}
	config += "[OUTPUT]\n    Name stdout\n    Match relay.*\n    Format json_lines\n\n"
	root := int64(0)
	no := false
	yes := true
	size := resource.MustParse("16Mi")
	pod.Volumes = append(pod.Volumes,
		corev1.Volume{Name: stateName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &size}}},
		corev1.Volume{Name: configName, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}},
	)
	pod.Containers = append(pod.Containers, corev1.Container{
		Name: name, Image: logRelayImage,
		Args:            []string{"-c", "/relay-config/fluent-bit.conf"},
		VolumeMounts:    mounts,
		SecurityContext: &corev1.SecurityContext{RunAsUser: &root, RunAsGroup: &root, AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
		},
	})
	cm.Data = map[string]string{"fluent-bit.conf": strings.TrimSpace(config) + "\n"}
	return cm, nil
}

func attachLogRelay(namespace, service string, deployment *appsv1.Deployment, sources []projectinput.LogFileSource) (*corev1.ConfigMap, error) {
	return buildLogRelay(namespace, service, &deployment.Spec.Template.Spec, sources)
}
