package conversion

import (
	"fmt"
	"reflect"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
)

type dependencyPlan struct {
	Selected    map[string]bool
	InitFor     map[string][]string
	Diagnostics []diagnostic.Diagnostic
}

// Conventional names opt in only through a matching dependency edge.
// Explicit selections remain supported, including validation of duplicates.
func conventionalInitServices(project *types.Project, explicit []string) []string {
	selected := append([]string(nil), explicit...)
	seen := map[string]bool{}
	for _, name := range explicit {
		seen[name] = true
	}
	for _, consumer := range project.ServiceNames() {
		name := consumer + "-init"
		_, exists := project.Services[name]
		_, depends := project.Services[consumer].DependsOn[name]
		if exists && depends && !seen[name] {
			selected = append(selected, name)
			seen[name] = true
		}
	}
	return selected
}

func planDependencies(project *types.Project, options Options) (dependencyPlan, error) {
	plan := dependencyPlan{Selected: map[string]bool{}, InitFor: map[string][]string{}}
	for _, name := range options.InitServices {
		service, ok := project.Services[name]
		if !ok || plan.Selected[name] {
			return plan, fmt.Errorf("--init-service must uniquely select an existing service: %s", name)
		}
		if service.Restart != "" && service.Restart != "no" {
			return plan, fmt.Errorf("selected init service %s must omit restart or use no", name)
		}
		if service.Hostname != "" {
			return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".hostname", Message: "selected init services share the consumer Pod hostname and cannot set an independent hostname"}
		}
		if len(service.GroupAdd) > 0 {
			return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".group_add", Message: "selected init services cannot set Pod-wide supplemental groups; group_add with init services is unsupported"}
		}
		if service.StopGracePeriod != nil {
			return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".stop_grace_period", Message: "selected init services cannot retain an independent Pod-wide termination budget; stop_grace_period with init services is unsupported"}
		}
		if len(service.Command) == 0 || service.HealthCheck != nil || len(service.Ports) > 0 || len(service.Expose) > 0 || len(service.DependsOn) > 0 || len(withoutWorkloadOptInLabels(service.Labels)) > 0 || service.Pid != "" {
			return plan, fmt.Errorf("selected init service %s requires an explicit command and no healthcheck, publication, routing, nested dependencies or host PID", name)
		}
		for network := range service.Networks {
			if network != "default" {
				return plan, fmt.Errorf("selected init service %s cannot retain independent Docker network membership", name)
			}
		}
		plan.Selected[name] = true
	}
	uses := map[string]int{}
	active := map[string]bool{}
	done := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if active[name] {
			return fmt.Errorf("cyclic Compose dependency graph is unsupported")
		}
		if done[name] {
			return nil
		}
		active[name] = true
		for _, dependency := range sortedStrings(project.Services[name].DependsOn) {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		delete(active, name)
		done[name] = true
		return nil
	}
	for _, name := range project.ServiceNames() {
		if err := visit(name); err != nil {
			return plan, err
		}
	}
	for _, name := range project.ServiceNames() {
		for _, dependency := range sortedStrings(project.Services[name].DependsOn) {
			setting := project.Services[name].DependsOn[dependency]
			other, ok := project.Services[dependency]
			if !ok || dependency == name || setting.Restart || !setting.Required {
				return plan, fmt.Errorf("service %s: missing/self/optional/restarting dependency cannot be translated", name)
			}
			if plan.Selected[dependency] {
				if project.Services[name].NetworkMode != other.NetworkMode {
					return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".network_mode", Message: "mixed network modes within one Pod are unsupported; initializer and consumer must agree on host, none or normal Pod networking"}
				}
				if project.Services[name].StopGracePeriod != nil {
					return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".stop_grace_period", Message: "consumer termination grace would also apply to its initContainers; stop_grace_period with init services is unsupported"}
				}
				if len(project.Services[name].GroupAdd) > 0 {
					return plan, diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".group_add", Message: "consumer supplemental groups would also apply to its initContainers; group_add with init services is unsupported"}
				}
				if project.Services[name].Pid == "host" {
					return plan, fmt.Errorf("init dependency %s cannot safely inherit consumer %s host PID namespace", dependency, name)
				}
				if setting.Condition != types.ServiceConditionCompletedSuccessfully {
					return plan, fmt.Errorf("service %s: selected init dependency %s requires service_completed_successfully", name, dependency)
				}
				uses[dependency]++
				plan.InitFor[name] = append(plan.InitFor[name], dependency)
				plan.Diagnostics = append(plan.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "services." + name + ".depends_on." + dependency, Message: "selected one-shot service becomes an initContainer: shares consumer Pod networking, retries failures under Pod restart policy, reruns per replacement pod; multiple initializers run serially in name order, not once/in parallel per Compose project"})
				continue
			}
			if options.DependencyPolicy != "app-retry" || (setting.Condition != types.ServiceConditionHealthy && setting.Condition != types.ServiceConditionStarted && setting.Condition != "") {
				return plan, fmt.Errorf("service %s: dependency %s requires --init-service for completed services or explicit --dependency-policy=app-retry for started/healthy services", name, dependency)
			}
			if setting.Condition == types.ServiceConditionHealthy {
				probe, err := readinessProbe(dependency, other.HealthCheck)
				if err != nil {
					return plan, err
				}
				if probe == nil {
					return plan, fmt.Errorf("healthy dependency %s needs an explicit translated healthcheck", dependency)
				}
			}
			plan.Diagnostics = append(plan.Diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: "services." + name + ".depends_on." + dependency, Message: "explicit app-retry policy: no cross-Deployment startup ordering or health wait is enforced; application must retry until dependencies are available; readiness gates traffic only"})
		}
	}
	for _, name := range sortedStrings(plan.Selected) {
		if uses[name] != 1 {
			return plan, fmt.Errorf("selected init service %s must have exactly one completed-successfully consumer", name)
		}
	}
	return plan, nil
}

func attachInitContainers(plan dependencyPlan, deployments map[string]*appsv1.Deployment) error {
	for _, consumer := range sortedStrings(plan.InitFor) {
		pod := &deployments[consumer].Spec.Template.Spec
		used := map[string]bool{}
		for _, container := range pod.Containers {
			used[container.Name] = true
		}
		for _, name := range plan.InitFor[consumer] {
			initPod := deployments[name].Spec.Template.Spec
			container := *initPod.Containers[0].DeepCopy()
			container.ReadinessProbe = nil
			container.Name = kubeName("init-" + name)
			if used[container.Name] {
				return fmt.Errorf("generated init container name collision for %s", consumer)
			}
			used[container.Name] = true
			renames := map[string]string{}
			for _, volume := range initPod.Volumes {
				match := ""
				names := map[string]bool{}
				for _, existing := range pod.Volumes {
					names[existing.Name] = true
					if volume.EmptyDir == nil && reflect.DeepEqual(existing.VolumeSource, volume.VolumeSource) {
						match = existing.Name
					}
				}
				if match == "" {
					match = volume.Name
					for counter := 0; names[match]; counter++ {
						match = hashedName("init-"+name+"-"+volume.Name, fmt.Sprintf("%s:%s:%d", name, volume.Name, counter), 63)
					}
					copied := *volume.DeepCopy()
					copied.Name = match
					pod.Volumes = append(pod.Volumes, copied)
				}
				renames[volume.Name] = match
			}
			for index := range container.VolumeMounts {
				container.VolumeMounts[index].Name = renames[container.VolumeMounts[index].Name]
			}
			pod.InitContainers = append(pod.InitContainers, container)
		}
	}
	return nil
}
