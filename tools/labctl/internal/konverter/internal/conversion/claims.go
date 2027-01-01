package conversion

import (
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/distribution/reference"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// StorageOptions explicitly opts into new RWO claims, never existing-claim updates.
type StorageOptions struct {
	CreateClaims   bool              `yaml:"createClaims"`
	DefaultSize    string            `yaml:"defaultSize"`
	StorageClass   string            `yaml:"storageClass"`
	BindClaims     map[string]string `yaml:"bindClaims"`
	ClaimSizes     map[string]string `yaml:"claimSizes"`
	OwnershipInits []OwnershipInit   `yaml:"ownershipInits"`
	AutoBindRoots  []string          `yaml:"autoBindRoots"`
	HostPaths      []string          `yaml:"hostPaths"`
}

type OwnershipInit struct {
	Service string `yaml:"service"`
	Source  string `yaml:"source"`
	Image   string `yaml:"image"`
	UID     int64  `yaml:"uid"`
	GID     int64  `yaml:"gid"`
}

var pinnedOwnershipImage = regexp.MustCompile(`@sha256:[a-f0-9]{64}$`)

func (s StorageOptions) Validate() error {
	seenHostPaths := map[string]bool{}
	for _, path := range s.HostPaths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || seenHostPaths[path] {
			return fmt.Errorf("hostPaths must be unique clean absolute paths other than /")
		}
		seenHostPaths[path] = true
		if s.BindClaims[path] != "" {
			return fmt.Errorf("hostPaths cannot also be bindClaims")
		}
	}
	for _, root := range s.AutoBindRoots {
		if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" {
			return fmt.Errorf("automatic bind roots must be clean absolute paths other than /")
		}
		if !s.CreateClaims {
			return fmt.Errorf("automatic bind roots require claim generation")
		}
	}
	names := map[string]bool{}
	for source, claim := range s.BindClaims {
		if !filepath.IsAbs(source) || filepath.Clean(source) != source || source == "/" {
			return fmt.Errorf("bindClaims sources must be clean absolute paths")
		}
		if len(validation.IsDNS1123Subdomain(claim)) != 0 || names[claim] {
			return fmt.Errorf("bindClaims must reference unique valid PVC names")
		}
		names[claim] = true
	}
	services := map[string]bool{}
	for _, init := range s.OwnershipInits {
		if !s.CreateClaims || init.Service == "" || services[init.Service] || s.BindClaims[init.Source] == "" || init.UID <= 0 || init.GID <= 0 {
			return fmt.Errorf("ownership initializers require claim generation, one mapped bind per service and positive UID/GID")
		}
		if !pinnedOwnershipImage.MatchString(init.Image) {
			return fmt.Errorf("ownership initializer requires a digest-pinned image")
		}
		if _, err := reference.ParseNormalizedNamed(init.Image); err != nil {
			return fmt.Errorf("ownership initializer image is invalid")
		}
		services[init.Service] = true
	}
	if !s.CreateClaims {
		if s.DefaultSize != "" || s.StorageClass != "" || len(s.ClaimSizes) != 0 {
			return fmt.Errorf("storage settings require createClaims: true")
		}
		return nil
	}
	if s.DefaultSize == "" && len(s.ClaimSizes) == 0 {
		return fmt.Errorf("storage requires a defaultSize or per-claim sizes")
	}
	for name, value := range s.ClaimSizes {
		if len(validation.IsDNS1123Subdomain(name)) != 0 || !validClaimSize(value) {
			return fmt.Errorf("claimSizes requires valid claim names and positive sizes")
		}
	}
	if s.DefaultSize != "" && !validClaimSize(s.DefaultSize) {
		return fmt.Errorf("storage defaultSize must be a positive Kubernetes quantity within int64 bytes")
	}
	if s.StorageClass == "" || len(validation.IsDNS1123Subdomain(s.StorageClass)) != 0 {
		return fmt.Errorf("storage requires an explicit valid storageClass")
	}
	return nil
}

func validClaimSize(value string) bool {
	size, err := resource.ParseQuantity(value)
	return err == nil && size.Sign() > 0 && size.Cmp(resource.MustParse("9223372036854775807")) <= 0
}

func generatedClaims(project *types.Project, options Options, namespace string) ([]*corev1.PersistentVolumeClaim, []diagnostic.Diagnostic, error) {
	if err := options.Storage.Validate(); err != nil {
		return nil, nil, err
	}
	if !options.Storage.CreateClaims {
		return nil, nil, nil
	}
	used := map[string]bool{}
	for _, service := range project.Services {
		for _, v := range service.Volumes {
			if v.Type == "volume" {
				used[v.Source] = true
			}
		}
	}
	names := map[string]string{}
	usedSizes := map[string]bool{}
	claimSize := func(name string) (resource.Quantity, error) {
		size := options.Storage.DefaultSize
		if explicit, ok := options.Storage.ClaimSizes[name]; ok {
			size = explicit
			usedSizes[name] = true
		}
		if size == "" {
			return resource.Quantity{}, fmt.Errorf("generated claim %s requires an explicit size", name)
		}
		return resource.MustParse(size), nil
	}
	var claims []*corev1.PersistentVolumeClaim
	for _, source := range sortedStrings(options.Storage.BindClaims) {
		claim := options.Storage.BindClaims[source]
		names[claim] = "explicit bind"
		class := options.Storage.StorageClass
		size, err := claimSize(claim)
		if err != nil {
			return nil, nil, err
		}
		claims = append(claims, &corev1.PersistentVolumeClaim{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			ObjectMeta: metav1.ObjectMeta{Name: claim, Namespace: namespace, Labels: labels(namespace, kubeName(claim))},
			Spec:       corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, StorageClassName: &class, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}}},
		})
	}
	for _, name := range sortedStrings(used) {
		definition, exists := project.Volumes[name]
		if !exists {
			continue
		}
		claim := name
		if options.Input != nil {
			if mapped, ok := options.Input.Claims[name]; ok {
				claim = mapped
			}
		}
		if claim == "" || len(validation.IsDNS1123Subdomain(claim)) != 0 {
			return nil, nil, fmt.Errorf("invalid generated PVC name for volume %s", name)
		}
		if previous, exists := names[claim]; exists {
			return nil, nil, fmt.Errorf("volumes %s and %s map to the same generated PVC", previous, name)
		}
		names[claim] = name
		if bool(definition.External) {
			continue
		}
		class := options.Storage.StorageClass
		size, err := claimSize(claim)
		if err != nil {
			return nil, nil, err
		}
		claims = append(claims, &corev1.PersistentVolumeClaim{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			ObjectMeta: metav1.ObjectMeta{Name: claim, Namespace: namespace, Labels: labels(namespace, kubeName(claim))},
			Spec:       corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, StorageClassName: &class, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}}},
		})
	}
	if len(usedSizes) != len(options.Storage.ClaimSizes) {
		return nil, nil, fmt.Errorf("claimSizes contains an unused generated claim")
	}
	var diagnostics []diagnostic.Diagnostic
	if len(claims) > 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "storage", Message: "explicit claim generation requests RWO storage; capacity enforcement, provisioning and durability depend on the selected StorageClass; local-path generally does not reserve capacity or enforce quotas; existing claims must not be resized or adopted"})
	}
	return claims, diagnostics, nil
}
