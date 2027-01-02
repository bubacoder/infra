package conversion

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/storageinventory"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

type nfsPlan struct {
	claims  map[string]string
	objects []runtime.Object
}

func planNFS(project *types.Project, inventory *storageinventory.Inventory, namespace string, input *projectinput.Metadata, hostPaths []string) (nfsPlan, error) {
	plan := nfsPlan{claims: map[string]string{}}
	if inventory == nil {
		return plan, nil
	}
	if err := inventory.Validate(); err != nil {
		return plan, err
	}
	exports := map[string]storageinventory.Export{}
	names := map[string]string{}
	for name, export := range inventory.Exports {
		exports[export.Source] = export
		names[export.Source] = name
	}
	used := map[string]bool{}
	namedClaims := map[string]bool{}
	for _, service := range project.Services {
		for _, volume := range service.Volumes {
			if volume.Type == "bind" && slices.Contains(hostPaths, volume.Source) {
				continue
			}
			if volume.Type == "volume" {
				claim := volume.Source
				if input != nil {
					if mapped, ok := input.Claims[claim]; ok {
						claim = mapped
					}
				}
				namedClaims[claim] = true
			}
			if volume.Type == "bind" && filepath.IsAbs(volume.Source) && filepath.Clean(volume.Source) != volume.Source && (inventory.Contains(volume.Source) || inventory.Contains(filepath.Clean(volume.Source))) {
				return nfsPlan{}, fmt.Errorf("NFS bind under a data root must be a clean absolute path")
			}
			if volume.Type != "bind" || !filepath.IsAbs(volume.Source) || !inventory.Contains(volume.Source) {
				continue
			}
			export, ok := exports[volume.Source]
			if !ok {
				return nfsPlan{}, fmt.Errorf("NFS inventory has no exact export for a bind under a configured data root")
			}
			if !volume.ReadOnly && export.Access != "read-write" {
				return nfsPlan{}, fmt.Errorf("writable bind requires an explicitly writable NFS export")
			}
			if volume.Bind != nil && volume.Bind.Propagation != "" && volume.Bind.Propagation != "private" && volume.Bind.Propagation != "rprivate" {
				return nfsPlan{}, fmt.Errorf("NFS bind does not support mount propagation")
			}
			if prior, exists := used[volume.Source]; exists && prior != volume.ReadOnly {
				return nfsPlan{}, fmt.Errorf("NFS export cannot share a claim across mixed read-only and writable mounts")
			}
			used[volume.Source] = volume.ReadOnly
		}
	}
	for _, source := range sortedStrings(used) {
		export := exports[source]
		readOnly := used[source]
		hash := sha256.Sum256([]byte(namespace + "\x00" + names[source]))
		name := fmt.Sprintf("nfs-%x", hash[:8])
		if namedClaims[name] {
			return nfsPlan{}, fmt.Errorf("generated NFS claim conflicts with a named volume claim")
		}
		plan.claims[source] = name
		class := ""
		mode := corev1.ReadWriteMany
		if readOnly {
			mode = corev1.ReadOnlyMany
		}
		pv := &corev1.PersistentVolume{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolume"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels(namespace, name)},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(export.Capacity)},
				AccessModes:                   []corev1.PersistentVolumeAccessMode{mode},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				StorageClassName:              class,
				ClaimRef:                      &corev1.ObjectReference{Namespace: namespace, Name: name},
				PersistentVolumeSource:        corev1.PersistentVolumeSource{NFS: &corev1.NFSVolumeSource{Server: inventory.Server, Path: export.ServerPath, ReadOnly: readOnly}},
			},
		}
		pvc := &corev1.PersistentVolumeClaim{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels(namespace, name)},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: name, StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{mode}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(export.Capacity)}}},
		}
		plan.objects = append(plan.objects, pv, pvc)
	}
	return plan, nil
}
