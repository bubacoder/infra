package conversion

import (
	"fmt"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ResourceValues are explicit Kubernetes quantities, not Compose resource settings.
type ResourceValues struct {
	CPU    *string `yaml:"cpu"`
	Memory *string `yaml:"memory"`
}

type ServiceResources struct {
	Requests ResourceValues `yaml:"requests"`
	Limits   ResourceValues `yaml:"limits"`
}

func planResources(project *types.Project, entries map[string]ServiceResources) (map[string]corev1.ResourceRequirements, error) {
	result := make(map[string]corev1.ResourceRequirements, len(entries))
	for name, entry := range entries {
		if _, ok := project.Services[name]; !ok {
			return nil, fmt.Errorf("resources: unknown service %q", name)
		}
		req := corev1.ResourceRequirements{}
		for _, group := range []struct {
			name string
			in   ResourceValues
			out  *corev1.ResourceList
		}{{"requests", entry.Requests, &req.Requests}, {"limits", entry.Limits, &req.Limits}} {
			for _, item := range []struct {
				name  corev1.ResourceName
				value *string
			}{{corev1.ResourceCPU, group.in.CPU}, {corev1.ResourceMemory, group.in.Memory}} {
				if item.value == nil {
					continue
				}
				q, err := resource.ParseQuantity(*item.value)
				if err != nil || q.Sign() <= 0 {
					return nil, fmt.Errorf("resources.%s.%s.%s: expected a positive Kubernetes quantity", name, group.name, item.name)
				}
				if *group.out == nil {
					*group.out = corev1.ResourceList{}
				}
				(*group.out)[item.name] = q
			}
		}
		if len(req.Requests)+len(req.Limits) == 0 {
			return nil, fmt.Errorf("resources.%s: at least one quantity is required", name)
		}
		for key, request := range req.Requests {
			if limit, ok := req.Limits[key]; ok && request.Cmp(limit) > 0 {
				return nil, fmt.Errorf("resources.%s: %s request exceeds limit", name, key)
			}
		}
		result[name] = req
	}
	return result, nil
}

func mergeResources(dst *corev1.ResourceRequirements, src corev1.ResourceRequirements) {
	if len(src.Requests) > 0 && dst.Requests == nil {
		dst.Requests = corev1.ResourceList{}
	}
	if len(src.Limits) > 0 && dst.Limits == nil {
		dst.Limits = corev1.ResourceList{}
	}
	for key, value := range src.Requests {
		dst.Requests[key] = value.DeepCopy()
	}
	for key, value := range src.Limits {
		dst.Limits[key] = value.DeepCopy()
	}
}
