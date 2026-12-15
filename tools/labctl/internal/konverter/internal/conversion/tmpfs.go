package conversion

import (
	"fmt"
	"path"
	"reflect"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func tmpfsStorage(service types.ServiceConfig, name string, volumes *[]corev1.Volume, mounts *[]corev1.VolumeMount) error {
	for index, value := range service.Tmpfs {
		target, size, err := projectinput.ParseTmpfs(value)
		if err != nil {
			return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".tmpfs", Message: err.Error()}
		}
		if err := appendTmpfs(name, "services."+name+".tmpfs", index, target, size, volumes, mounts); err != nil {
			return err
		}
	}
	for index, volume := range service.Volumes {
		if volume.Type != "tmpfs" {
			continue
		}
		field := "services." + name + ".volumes"
		invalid := func() error {
			return diagnostic.Diagnostic{Code: "unsupported", Path: field, Message: "long-form tmpfs supports only a clean absolute non-root target and optional positive size; mode, ownership and other mount options are unsupported"}
		}
		target, parsedSize, err := projectinput.ParseTmpfs(volume.Target)
		if err != nil || target != volume.Target || parsedSize != nil {
			return invalid()
		}
		var size *int64
		if volume.Tmpfs != nil {
			if volume.Tmpfs.Mode != 0 || len(volume.Tmpfs.Extensions) > 0 || volume.Tmpfs.Size < 0 {
				return invalid()
			}
			if volume.Tmpfs.Size > 0 {
				bytes := int64(volume.Tmpfs.Size)
				size = &bytes
			}
		}
		volume.Type = ""
		volume.Target = ""
		volume.Tmpfs = nil
		if !reflect.DeepEqual(volume, types.ServiceVolumeConfig{}) {
			return invalid()
		}
		if err := appendTmpfs(name, field, len(service.Tmpfs)+index, target, size, volumes, mounts); err != nil {
			return err
		}
	}
	return nil
}

func appendTmpfs(name, field string, index int, target string, size *int64, volumes *[]corev1.Volume, mounts *[]corev1.VolumeMount) error {
	for _, existing := range *mounts {
		other := path.Clean(existing.MountPath)
		if target == other || other == "/" || strings.HasPrefix(target, other+"/") || strings.HasPrefix(other, target+"/") {
			return diagnostic.Diagnostic{Code: "invalid", Path: field, Message: "tmpfs cannot duplicate, contain or be nested inside another mount; no mount or data is silently hidden"}
		}
	}
	memory := &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}
	if size != nil {
		memory.SizeLimit = resource.NewQuantity(*size, resource.BinarySI)
	}
	if err := appendPrivateVolume(name, volumes, mounts, fmt.Sprintf("konverter-tmpfs-%d", index), corev1.Volume{VolumeSource: corev1.VolumeSource{EmptyDir: memory}}, corev1.VolumeMount{MountPath: target}); err != nil {
		return err
	}
	return nil
}

func hasTmpfs(service types.ServiceConfig) bool {
	if len(service.Tmpfs) > 0 {
		return true
	}
	for _, volume := range service.Volumes {
		if volume.Type == "tmpfs" {
			return true
		}
	}
	return false
}
