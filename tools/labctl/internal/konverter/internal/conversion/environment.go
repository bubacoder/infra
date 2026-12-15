package conversion

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

var portableEnvironmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func containerEnvironment(service string, values types.MappingWithEquals) ([]corev1.EnvVar, error) {
	var result []corev1.EnvVar
	for _, name := range sortedStrings(values) {
		if !portableEnvironmentName.MatchString(name) {
			return nil, fmt.Errorf("service %s: environment names must use portable identifier syntax (value withheld)", service)
		}
		if values[name] == nil {
			return nil, fmt.Errorf("service %s: unresolved environment variable %s; supply an explicit value or --env %s=VALUE; removing image-defined environment variables is unsupported", service, name, name)
		}
		// Compose already expanded the input. Escape every dollar to prevent
		// kubelet's dependent-env expansion from changing literal $(VAR)/$$ data.
		result = append(result, corev1.EnvVar{Name: name, Value: strings.ReplaceAll(*values[name], "$", "$$")})
	}
	return result, nil
}

func literalContainerCommand(values []string) []string {
	var result []string
	for _, value := range values {
		result = append(result, strings.ReplaceAll(value, "$", "$$"))
	}
	return result
}
