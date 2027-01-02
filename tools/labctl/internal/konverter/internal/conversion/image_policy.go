package conversion

import (
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/distribution/reference"
	corev1 "k8s.io/api/core/v1"
)

func imagePullPolicy(service types.ServiceConfig, name string) (corev1.PullPolicy, error) {
	var policy corev1.PullPolicy
	switch service.PullPolicy {
	case "":
		return "", nil
	case "always":
		policy = corev1.PullAlways
	case "never":
		policy = corev1.PullNever
	case "missing":
		policy = corev1.PullIfNotPresent
	default:
		return "", diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".pull_policy", Message: "only always, never and missing pull policies are translated; build, refresh, time-based and other policies are unsupported"}
	}
	image, err := reference.ParseNormalizedNamed(service.Image)
	if err != nil {
		return "", diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".image", Message: "image reference must be valid to translate pull_policy; reference withheld"}
	}
	if policy == corev1.PullIfNotPresent {
		if tagged, ok := reference.TagNameOnly(image).(reference.Tagged); ok && tagged.Tag() == "latest" {
			return corev1.PullAlways, nil
		}
	}
	return policy, nil
}
