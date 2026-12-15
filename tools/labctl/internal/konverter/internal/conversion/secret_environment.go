package conversion

import (
	"fmt"
	"sort"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func validateSecretEnvironment(project *types.Project, entries map[string]map[string]projectinput.SecretReference) error {
	for service, values := range entries {
		s, ok := project.Services[service]
		if !ok || len(values) == 0 {
			return fmt.Errorf("secretEnvironment: unknown service or empty mapping")
		}
		for name, ref := range values {
			if len(validation.IsEnvVarName(name)) != 0 || len(validation.IsDNS1123Subdomain(ref.Name)) != 0 || len(validation.IsConfigMapKey(ref.Key)) != 0 {
				return fmt.Errorf("secretEnvironment: invalid environment variable or Secret reference")
			}
			if _, exists := s.Environment[name]; exists {
				return fmt.Errorf("secretEnvironment: selected value must be removed before conversion")
			}
		}
	}
	return nil
}

func appendSecretEnvironment(env []corev1.EnvVar, entries map[string]projectinput.SecretReference) []corev1.EnvVar {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		ref := entries[key]
		env = append(env, corev1.EnvVar{Name: key, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: ref.Name}, Key: ref.Key}}})
	}
	return env
}
