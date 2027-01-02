package conversion

import (
	"fmt"
	"math"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

func readinessProbe(service string, health *types.HealthCheckConfig) (*corev1.Probe, error) {
	if health == nil || health.Disable {
		return nil, nil
	}
	if len(health.Test) == 1 && health.Test[0] == "NONE" {
		return nil, nil
	}
	invalid := func() error {
		return fmt.Errorf("service %s: healthcheck requires an explicit CMD or single CMD-SHELL command; image healthcheck inheritance/start_interval or invalid timings are unsupported (command withheld)", service)
	}
	if health.StartInterval != nil && *health.StartInterval != 0 {
		return nil, invalid()
	}
	if len(health.Test) < 2 || health.Test[1] == "" {
		return nil, invalid()
	}
	var command []string
	switch health.Test[0] {
	case "CMD":
		command = append([]string(nil), health.Test[1:]...)
	case "CMD-SHELL":
		if len(health.Test) != 2 {
			return nil, invalid()
		}
		command = []string{"/bin/sh", "-c", health.Test[1]}
	default:
		return nil, invalid()
	}
	seconds := func(value *types.Duration, fallback int32) (int32, error) {
		if value == nil || *value == 0 {
			return fallback, nil
		}
		d := time.Duration(*value)
		if d < 0 {
			return 0, invalid()
		}
		n := int64(d / time.Second)
		if d%time.Second != 0 {
			n++
		}
		if n > math.MaxInt32 {
			return 0, invalid()
		}
		return int32(n), nil
	}
	period, err := seconds(health.Interval, 30)
	if err != nil {
		return nil, err
	}
	timeout, err := seconds(health.Timeout, 30)
	if err != nil {
		return nil, err
	}
	delay, err := seconds(health.StartPeriod, 0)
	if err != nil {
		return nil, err
	}
	retries := int32(3)
	if health.Retries != nil {
		if *health.Retries < 1 || *health.Retries > math.MaxInt32 {
			return nil, invalid()
		}
		retries = int32(*health.Retries)
	}
	// Exec probes do not perform container command/args variable expansion.
	// Preserve dollars here; a requested shell expands them inside the process.
	return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: command}}, PeriodSeconds: period, TimeoutSeconds: timeout, InitialDelaySeconds: delay, FailureThreshold: retries, SuccessThreshold: 1}, nil
}
