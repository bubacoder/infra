package conversion

import (
	"fmt"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func configSource(source string) bool {
	if filepath.IsAbs(source) {
		return false
	}
	var parts []string
	for _, p := range strings.Split(source, "/") {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	return len(parts) > 0 && parts[0] == "config"
}

func storage(service types.ServiceConfig, name string, input *projectinput.Metadata, refs map[int][]configReference, allowUnsupported bool, nfsClaims map[string]string) ([]corev1.Volume, []corev1.VolumeMount, []diagnostic.Diagnostic, error) {
	definitions := map[string]corev1.Volume{}
	proposed := map[string]string{}
	type mountRecord struct {
		identity string
		mount    corev1.VolumeMount
	}
	var records []mountRecord
	var diagnostics []diagnostic.Diagnostic
	add := func(identity, desired string, volume corev1.Volume, mount corev1.VolumeMount) {
		definitions[identity] = volume
		proposed[identity] = kubeName(desired)
		records = append(records, mountRecord{identity, mount})
	}
	for index, volume := range service.Volumes {
		if volume.Type == "tmpfs" {
			continue
		} // Validated/appended with service.tmpfs.
		if !strings.HasPrefix(volume.Target, "/") {
			return nil, nil, nil, fmt.Errorf("service %s: volume targets must be absolute container paths", name)
		}
		if volume.Consistency != "" || volume.Tmpfs != nil || volume.Image != nil {
			return nil, nil, nil, fmt.Errorf("service %s: unsupported volume type/options", name)
		}
		if volume.Volume != nil && (volume.Volume.NoCopy || volume.Volume.Subpath != "" || len(volume.Volume.Labels) > 0) {
			return nil, nil, nil, fmt.Errorf("service %s: named-volume nocopy/subpath/labels are not translated", name)
		}
		if volume.Bind != nil && (volume.Bind.SELinux != "" || volume.Bind.Recursive != "") {
			return nil, nil, nil, fmt.Errorf("service %s: SELinux and recursive bind options are unsupported", name)
		}
		if volume.Type == "bind" && configSource(volume.Source) {
			if len(refs[index]) == 0 {
				return nil, nil, nil, fmt.Errorf("service %s: config bytes must be supplied by compose.LoadBundle before conversion", name)
			}
			if !volume.ReadOnly {
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "services." + name + ".volumes", Message: "config files are projected read-only through ConfigMaps, with no live subPath updates"})
			}
			for _, ref := range refs[index] {
				add("config:"+ref.Name, ref.Name, corev1.Volume{VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: ref.Name}}}}, corev1.VolumeMount{MountPath: ref.Target, ReadOnly: true, SubPath: ref.Key})
			}
			continue
		}
		mount := corev1.VolumeMount{MountPath: volume.Target, ReadOnly: volume.ReadOnly}
		switch volume.Type {
		case "bind":
			if !filepath.IsAbs(volume.Source) {
				if allowUnsupported {
					diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + name + ".volumes", Message: "explicit --allow-unsupported: relative bind outside ./config omitted; runtime behavior is not preserved"})
					continue
				}
				return nil, nil, nil, fmt.Errorf("service %s: relative binds outside ./config are not supported; specify an explicit absolute node path or a named PVC", name)
			}
			if claim, ok := nfsClaims[volume.Source]; ok {
				add("pvc:"+claim, claim, corev1.Volume{VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}, mount)
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "services." + name + ".volumes", Message: "explicit bind-to-PVC mapping changes the storage source; no host data is copied, and permissions, provisioning and recovery require independent verification"})
				continue
			}
			typeOf := hostPathType(volume.Source)
			if volume.Bind != nil && !bool(volume.Bind.CreateHostPath) {
				if typeOf == corev1.HostPathDirectoryOrCreate {
					typeOf = corev1.HostPathDirectory
				}
				if typeOf == corev1.HostPathFileOrCreate {
					typeOf = corev1.HostPathFile
				}
			}
			if volume.Bind != nil {
				propagation := volume.Bind.Propagation
				switch propagation {
				case "", "rprivate", "private":
				case "rslave", "slave":
					p := corev1.MountPropagationHostToContainer
					mount.MountPropagation = &p
				case "rshared", "shared":
					if !service.Privileged {
						return nil, nil, nil, fmt.Errorf("service %s: Bidirectional mount propagation requires explicit privileged: true; privileges are never granted automatically", name)
					}
					p := corev1.MountPropagationBidirectional
					mount.MountPropagation = &p
				default:
					return nil, nil, nil, fmt.Errorf("service %s: unsupported bind propagation %s", name, propagation)
				}
				if volume.Bind.Propagation == "slave" || volume.Bind.Propagation == "shared" || volume.Bind.Propagation == "private" {
					diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "deprecated", Path: "services." + name + ".volumes", Message: "use recursive rslave/rshared/rprivate propagation syntax"})
				}
			}
			identity := "host:" + volume.Source + ":" + string(typeOf)
			add(identity, "host-"+path.Base(volume.Source), corev1.Volume{VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: volume.Source, Type: &typeOf}}}, mount)
		case "volume":
			claim := volume.Source
			if input != nil {
				if value, ok := input.Claims[volume.Source]; ok {
					claim = value
				}
			}
			if claim == "" || len(validation.IsDNS1123Subdomain(claim)) != 0 {
				return nil, nil, nil, fmt.Errorf("service %s: PVC reference must be an existing Kubernetes-valid claim name; set top-level volumes.<name>.name if necessary", name)
			}
			add("pvc:"+claim, claim, corev1.Volume{VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}, mount)
		default:
			return nil, nil, nil, fmt.Errorf("service %s: only host binds, config binds and named PVC volumes are translated", name)
		}
	}
	names := allocateNames(proposed)
	var volumes []corev1.Volume
	for _, identity := range sortedStrings(definitions) {
		volume := definitions[identity]
		volume.Name = names[identity]
		volumes = append(volumes, volume)
	}
	var mounts []corev1.VolumeMount
	targets := map[string]corev1.VolumeMount{}
	for _, record := range records {
		mount := record.mount
		mount.Name = names[record.identity]
		if old, exists := targets[mount.MountPath]; exists {
			if reflect.DeepEqual(old, mount) {
				continue
			}
			return nil, nil, nil, fmt.Errorf("service %s: conflicting mounts at %s", name, mount.MountPath)
		}
		targets[mount.MountPath] = mount
		mounts = append(mounts, mount)
	}
	if len(service.Volumes) > 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "storage", Path: "services." + name + ".volumes", Message: "hostPath refers to cluster node paths; named volumes reference PVCs; claims must already exist unless explicitly generated through storage configuration"})
	}
	return volumes, mounts, diagnostics, nil
}

func hostPathType(source string) corev1.HostPathType {
	lower := strings.ToLower(source)
	if strings.HasSuffix(lower, ".sock") {
		return corev1.HostPathSocket
	}
	for _, extension := range []string{".pid", ".log", ".conf", ".yaml", ".yml", ".json", ".xml", ".txt", ".db"} {
		if strings.HasSuffix(lower, extension) {
			return corev1.HostPathFileOrCreate
		}
	}
	return corev1.HostPathDirectoryOrCreate
}
