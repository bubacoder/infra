package conversion

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	rolloutStrategyLabel        = "konverter.rollout.strategy"
	rolloutMaxSurgeLabel        = "konverter.rollout.max-surge"
	rolloutMaxUnavailableLabel  = "konverter.rollout.max-unavailable"
	rolloutMinReadySecondsLabel = "konverter.rollout.min-ready-seconds"
)

type rolloutPlan struct {
	strategy        appsv1.DeploymentStrategy
	minReadySeconds int32
	rolling         bool
}

func rolloutForService(name string, service types.ServiceConfig) (rolloutPlan, error) {
	values := map[string]string{}
	for key, value := range service.Labels {
		lower := strings.ToLower(key)
		switch lower {
		case rolloutStrategyLabel, rolloutMaxSurgeLabel, rolloutMaxUnavailableLabel, rolloutMinReadySecondsLabel:
			if _, exists := values[lower]; exists {
				return rolloutPlan{}, invalidRollout(name, "duplicate case-insensitive rollout label")
			}
			values[lower] = value
		}
	}
	strategy, exists := values[rolloutStrategyLabel]
	if !exists {
		if len(values) != 0 {
			return rolloutPlan{}, invalidRollout(name, "rollout parameters require konverter.rollout.strategy")
		}
		return rolloutPlan{}, nil
	}
	if strategy == "recreate" {
		if len(values) != 1 {
			return rolloutPlan{}, invalidRollout(name, "Recreate does not accept rolling parameters")
		}
		return rolloutPlan{strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}}, nil
	}
	if strategy != "rolling" {
		return rolloutPlan{}, invalidRollout(name, "strategy must be rolling or recreate")
	}
	if service.NetworkMode == "host" || len(service.Volumes) != 0 {
		return rolloutPlan{}, invalidRollout(name, "rolling is supported only for workloads without host networking or volumes")
	}
	surge, err := rolloutIntOrPercent(values[rolloutMaxSurgeLabel], 1, false)
	if err != nil {
		return rolloutPlan{}, invalidRollout(name, "max-surge must be a non-negative integer or percentage")
	}
	unavailable, err := rolloutIntOrPercent(values[rolloutMaxUnavailableLabel], 0, true)
	if err != nil {
		return rolloutPlan{}, invalidRollout(name, "max-unavailable must be a non-negative integer or percentage up to 100%")
	}
	ready := int64(0)
	if value, ok := values[rolloutMinReadySecondsLabel]; ok {
		ready, err = strconv.ParseInt(value, 10, 32)
		if err != nil || ready < 0 {
			return rolloutPlan{}, invalidRollout(name, "min-ready-seconds must be a non-negative integer")
		}
	}
	return rolloutPlan{strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{MaxSurge: &surge, MaxUnavailable: &unavailable}}, minReadySeconds: int32(ready), rolling: true}, nil
}

func rolloutIntOrPercent(value string, fallback int, limitedPercent bool) (intstr.IntOrString, error) {
	if value == "" {
		return intstr.FromInt(fallback), nil
	}
	if strings.HasSuffix(value, "%") {
		percent, err := strconv.ParseInt(strings.TrimSuffix(value, "%"), 10, 32)
		if err != nil || percent < 0 || (limitedPercent && percent > 100) {
			return intstr.IntOrString{}, fmt.Errorf("invalid percentage")
		}
		return intstr.FromString(value), nil
	}
	number, err := strconv.ParseInt(value, 10, 32)
	if err != nil || number < 0 {
		return intstr.IntOrString{}, fmt.Errorf("invalid number")
	}
	return intstr.FromInt(int(number)), nil
}

func invalidRollout(service, message string) error {
	return diagnostic.Diagnostic{Code: "invalid", Path: "services." + service + ".labels", Message: message}
}
