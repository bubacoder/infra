// Package devicepolicy validates explicit device profiles without probing hardware.
package devicepolicy

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// Label selects a configuration-defined device profile for a Compose service.
const Label = "konverter.device-profile"

// Resource identifies an existing provider's advertised extended resource.
type Resource struct {
	Name     string `yaml:"name"`
	Quantity int64  `yaml:"quantity"`
}

// Mapping describes one explicit device path and permission set.
type Mapping struct {
	Source      string `yaml:"source"`
	Target      string `yaml:"target"`
	Permissions string `yaml:"permissions"`
}

// Profile binds an exact device set to a provider resource and sharing assertion.
type Profile struct {
	Sharing  string    `yaml:"sharing"`
	Mappings []Mapping `yaml:"mappings"`
	Resource Resource  `yaml:"resource"`
}

// Options controls rejection, omission or profile-based translation of devices.
type Options struct {
	Policy   string             `yaml:"policy"`
	Profiles map[string]Profile `yaml:"profiles"`
}

// Mode returns the explicit policy, defaulting to reject.
func (o Options) Mode() string {
	if o.Policy == "" {
		return "reject"
	}
	return o.Policy
}

// Validate checks the policy and every configured profile, including unused ones.
func (o Options) Validate() error {
	if o.Mode() != "reject" && o.Mode() != "disabled" && o.Mode() != "enabled" {
		return fmt.Errorf("devices.policy must be reject, disabled or enabled")
	}
	names := make([]string, 0, len(o.Profiles))
	for name := range o.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if len(validation.IsDNS1123Label(name)) != 0 {
			return fmt.Errorf("device profile names must be lowercase DNS labels")
		}
		profile := o.Profiles[name]
		invalid := func() error {
			return fmt.Errorf("devices.profiles.%s: require explicit shared/exclusive sharing, unique device mappings, a qualified extended resource name and positive integer quantity", name)
		}
		if (profile.Sharing != "shared" && profile.Sharing != "exclusive") ||
			len(profile.Mappings) == 0 ||
			!extendedResource(profile.Resource.Name) ||
			profile.Resource.Quantity <= 0 {
			return invalid()
		}
		seen := map[string]bool{}
		sources, targets := map[string]bool{}, map[string]bool{}
		for _, mapping := range profile.Mappings {
			key, err := mappingKey(mapping)
			if err != nil || seen[key] || sources[mapping.Source] || targets[mapping.Target] {
				return invalid()
			}
			seen[key] = true
			sources[mapping.Source], targets[mapping.Target] = true, true
		}
	}
	return nil
}

func extendedResource(name string) bool {
	domain, _, ok := strings.Cut(name, "/")
	if !ok || strings.HasPrefix(name, "requests.") ||
		len(validation.IsQualifiedName(name)) != 0 ||
		len(validation.IsDNS1123Subdomain(domain)) != 0 {
		return false
	}
	return domain != "kubernetes.io" && !strings.HasSuffix(domain, ".kubernetes.io") &&
		domain != "k8s.io" && !strings.HasSuffix(domain, ".k8s.io")
}

func mappingKey(mapping Mapping) (string, error) {
	for _, value := range []string{mapping.Source, mapping.Target} {
		if !strings.HasPrefix(value, "/dev/") || path.Clean(value) != value || strings.ContainsAny(value, "*?[]:$\\\x00\n\r") {
			return "", fmt.Errorf("require clean, explicit device paths under /dev")
		}
	}
	permissions := ""
	for _, permission := range "rwm" {
		if strings.ContainsRune(mapping.Permissions, permission) {
			permissions += string(permission)
		}
	}
	if permissions == "" || len(permissions) != len(mapping.Permissions) {
		return "", fmt.Errorf("device permissions must be a nonempty subset of rwm without duplicates")
	}
	return mapping.Source + "\x00" + mapping.Target + "\x00" + permissions, nil
}

// Plan contains a container-local resource request and its diagnostics.
type Plan struct {
	Resource    Resource
	Diagnostics []diagnostic.Diagnostic
}

// PlanService matches an exact device set; declared also captures raw declarations
// intentionally removed before interpolation in disabled mode.
func (o Options) PlanService(name string, service types.ServiceConfig, declared bool) (Plan, error) {
	invalid := func(message string) (Plan, error) {
		return Plan{}, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".devices", Message: message}
	}
	present, selected := false, ""
	for key, value := range service.Labels {
		if strings.EqualFold(key, Label) {
			if present {
				return invalid("duplicate case-insensitive device-profile label")
			}
			present, selected = true, value
		}
	}
	declared = declared || service.Devices != nil
	profile, known := o.Profiles[selected]
	if present && (len(validation.IsDNS1123Label(selected)) != 0 || !known) {
		return invalid("device-profile label must select a configured profile; unknown or malformed profiles are never omitted")
	}
	if present && !declared {
		return invalid("device-profile label requires a Compose devices declaration; labels never invent device access")
	}
	if !declared {
		return Plan{}, nil
	}
	switch o.Mode() {
	case "reject":
		return invalid("device declarations require an explicit devices policy: disabled for intentional omission, or enabled with a configured per-service profile; partial conversion does not bypass device policy")
	case "disabled":
		return Plan{Diagnostics: []diagnostic.Diagnostic{{Code: "unsupported-omitted", Path: "services." + name + ".devices", Message: "devices omitted: explicit disabled device policy generates no device resource requests or mounts; hardware acceleration/access is not preserved; application images/settings may still require devices; existing explicit privileges and groups remain unchanged"}}}, nil
	case "enabled":
	default:
		return invalid("unknown device policy")
	}
	if !present || len(service.Devices) == 0 || len(service.Devices) != len(profile.Mappings) {
		return invalid("enabled device support requires a per-service profile matching the complete nonempty device declaration")
	}
	expected := map[string]bool{}
	for _, mapping := range profile.Mappings {
		key, _ := mappingKey(mapping) // Options.Validate runs at each public input boundary.
		expected[key] = true
	}
	for _, device := range service.Devices {
		permissions := device.Permissions
		if permissions == "" {
			permissions = "rwm" // Compose's omitted permission default.
		}
		target := device.Target
		if target == "" {
			target = device.Source // Compose's omitted destination default.
		}
		key, err := mappingKey(Mapping{Source: device.Source, Target: target, Permissions: permissions})
		if err != nil || !expected[key] || len(device.Extensions) != 0 {
			return invalid("devices do not exactly match the profile's source, target and permission set; CDI expressions, duplicates and partial matches are unsupported")
		}
		delete(expected, key)
	}
	return Plan{Resource: profile.Resource, Diagnostics: []diagnostic.Diagnostic{{Code: "external-dependency", Path: "services." + name + ".devices", Message: "explicit device profile requests " + profile.Resource.Name + ": device injection, paths/permissions and " + profile.Sharing + " access depend on an existing correctly configured plugin or DRA extended-resource provider; no plugin, privilege, groups, host mounts or sharing slots are inferred; shared access does not guarantee memory/performance isolation; missing resources leave Pods Pending, not CPU fallback"}}}, nil
}
