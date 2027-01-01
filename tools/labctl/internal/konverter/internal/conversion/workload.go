package conversion

import (
	"fmt"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

type serviceSettings struct {
	pullPolicy corev1.PullPolicy
	rollout    rolloutPlan
}

// Validate service settings before reserving resource names or building the Pod.
// Keep this order stable: direct callers can supply several invalid settings.
func validateService(name string, service types.ServiceConfig, initializer bool) (serviceSettings, []diagnostic.Diagnostic, error) {
	path := "services." + name
	rollout, err := rolloutForService(name, service)
	if err != nil {
		return serviceSettings{}, nil, err
	}
	if initializer && rollout.strategy.Type != "" {
		return serviceSettings{}, nil, invalidRollout(name, "an initializer cannot have an independent rollout strategy")
	}
	var diagnostics []diagnostic.Diagnostic
	if service.CPUShares != 0 {
		diagnostics = append(diagnostics, projectinput.CPUSharesOmission(name))
	}
	if service.ExtraHosts != nil {
		diagnostics = append(diagnostics, projectinput.ExtraHostsOmission(name))
	}
	if service.Ulimits != nil {
		diagnostics = append(diagnostics, projectinput.UlimitsOmission(name))
	}
	if service.PidsLimit != 0 {
		diagnostics = append(diagnostics, projectinput.PidsLimitOmission(name))
	}
	if service.Image == "" {
		return serviceSettings{}, nil, diagnostic.Diagnostic{Code: "invalid", Path: path + ".image", Message: "provide a published container image; image building is not supported"}
	}
	pullPolicy, err := imagePullPolicy(service, name)
	if err != nil {
		return serviceSettings{}, nil, err
	}
	if service.PullPolicy != "" {
		message := "explicit pull policy applies on Kubernetes container starts; registry access and per-node image caches determine success; no images are built or imported"
		if pullPolicy == corev1.PullNever {
			message += "; Never requires the image to be cached on each eligible node"
		}
		if service.PullPolicy == "missing" && pullPolicy == corev1.PullAlways {
			message += "; Compose missing always pulls latest, including untagged non-digest images, so Always is used"
		}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".pull_policy", Message: message})
	}
	if service.Hostname != "" {
		if len(validation.IsDNS1123Label(service.Hostname)) != 0 {
			return serviceSettings{}, nil, diagnostic.Diagnostic{Code: "invalid", Path: path + ".hostname", Message: "hostname must be a lowercase DNS label of at most 63 characters; dotted hostnames and DNS aliases are not translated"}
		}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".hostname", Message: "explicit hostname sets the Pod hostname only; no Compose DNS aliases, Service names or subdomain records are generated"})
	}
	if !initializer {
		switch service.Restart {
		case "", "always", "unless-stopped":
		default:
			return serviceSettings{}, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path + ".restart", Message: "Deployments require restartPolicy Always; omit restart or use always/unless-stopped; use a Job for one-shot workloads"}
		}
	}
	if service.Restart == "unless-stopped" {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".restart", Message: "unless-stopped maps to Always; Deployments have no persistent Docker stop state"})
	}
	if (service.Command != nil && len(service.Command) == 0) || (service.Entrypoint != nil && len(service.Entrypoint) == 0) || (service.Entrypoint != nil && service.Command == nil) {
		return serviceSettings{}, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path, Message: "clearing image command/entrypoint defaults cannot be translated faithfully; supply non-empty command and entrypoint together, or command alone"}
	}
	return serviceSettings{pullPolicy: pullPolicy, rollout: rollout}, diagnostics, nil
}

func buildServicePod(name string, service types.ServiceConfig, pullPolicy corev1.PullPolicy, options Options, references map[int][]configReference, bindClaims map[string]string) (corev1.PodSpec, []diagnostic.Diagnostic, error) {
	path := "services." + name
	containerName := kubeName(name)
	if service.ContainerName != "" {
		containerName = kubeName(service.ContainerName)
	}
	explicitPrivilege := false
	if options.Input != nil {
		_, explicitPrivilege = options.Input.Privileged[name]
	}
	containerSecurity, hostPID, diagnostics, err := security(service, name, explicitPrivilege)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	podSecurity, err := supplementalGroups(service, name)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if podSecurity != nil {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".group_add", Message: "explicit supplemental groups use SupplementalGroupsPolicy Strict, requiring node/runtime support; image-defined supplementary groups are not merged; no fsGroup, ownership changes or device access are inferred"})
	}
	volumes, mounts, storageDiagnostics, err := storage(service, name, options.Input, references, options.AllowUnsupported, bindClaims)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	diagnostics = append(diagnostics, storageDiagnostics...)
	if err := extraStorage(service, name, options.SecretMappings, &volumes, &mounts); err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if err := tmpfsStorage(service, name, &volumes, &mounts); err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if hasTmpfs(service) {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".tmpfs", Message: "tmpfs uses private memory emptyDir volumes: data survives container restarts within the same Pod and is removed on Pod replacement; usage counts against memory; unsized limits, mount flags and ownership use node/runtime defaults, not Docker defaults; no memory limit, ownership change or privilege is inferred"})
	}
	if service.ShmSize > 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".shm_size", Message: "/dev/shm uses a size-limited memory emptyDir; its usage counts toward pod/node memory, and does not set a container memory limit"})
	}
	if len(service.Secrets) > 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "external-secret", Path: path + ".secrets", Message: "read-only file mounts reference existing same-namespace Secret keys; source values are never read/generated; subPath files do not update live"})
	}
	loggingPolicy := options.LoggingPolicy
	if options.Input != nil {
		if policy, ok := options.Input.LoggingPolicy[name]; ok {
			loggingPolicy = policy
		}
	}
	if err := checkLogging(service, name, loggingPolicy); err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if service.Logging != nil {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".logging", Message: "explicit cluster logging policy: Docker json-file rotation options are not applied; node/kubelet logging configuration remains unchanged"})
	}
	env, err := containerEnvironment(name, service.Environment)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if len(env) > 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "plaintext-environment", Path: path + ".environment", Message: "inline environment values are stored in plaintext in generated manifests; no Secrets are generated; protect output files"})
	}
	env = appendSecretEnvironment(env, options.SecretEnvironment[name])
	command := options.WorkloadOverrides[name].ReadinessCommand
	health := service.HealthCheck
	inherited := len(command) > 0 && health != nil && !health.Disable && len(health.Test) == 0 &&
		health.Interval == nil && health.Timeout == nil && health.StartPeriod == nil && health.StartInterval == nil && health.Retries == nil
	if inherited {
		health = nil
		diagnostics = append(diagnostics, diagnostic.Diagnostic{
			Code: "explicit-omission", Path: path + ".healthcheck",
			Message: "image-inherited healthcheck and its timing are not inspected or preserved; the explicit Kubernetes readiness command is used instead",
		})
	}
	probe, err := readinessProbe(name, health)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if len(command) > 0 {
		if probe != nil {
			return corev1.PodSpec{}, nil, fmt.Errorf("explicit readiness command cannot replace a Compose healthcheck")
		}
		probe = &corev1.Probe{
			ProbeHandler:  corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: append([]string(nil), command...)}},
			PeriodSeconds: 10, TimeoutSeconds: 5, FailureThreshold: 3,
		}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{
			Code: "availability", Path: path + ".readinessProbe",
			Message: "explicit Kubernetes-only readiness command controls traffic admission but does not restart the container",
		})
	}
	if http := options.WorkloadOverrides[name].ReadinessHTTP; http != nil {
		probe = &corev1.Probe{
			ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: http.Path, Port: intstr.FromInt32(http.Port)}},
			PeriodSeconds: 10, TimeoutSeconds: 5, FailureThreshold: 3,
		}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{
			Code: "availability", Path: path + ".readinessProbe",
			Message: "HTTP readiness checks the Pod endpoint, not response content or ingress",
		})
	} else if probe != nil {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".healthcheck", Message: "healthcheck gates Kubernetes readiness only; no restart/liveness behavior. start_period becomes initial delay, durations round up to seconds; Docker grace/scheduling semantics differ"})
	}
	grace, err := terminationGracePeriod(service.StopGracePeriod, name)
	if err != nil {
		return corev1.PodSpec{}, nil, err
	}
	if grace != nil {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "approximation", Path: path + ".stop_grace_period", Message: "explicit stop_grace_period sets a Pod-wide termination budget; Kubernetes signal/shutdown semantics apply, including for zero; no per-container timeout or stop-signal override is inferred"})
	}
	return corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyAlways,
		TerminationGracePeriodSeconds: grace,
		Hostname:                      service.Hostname,
		HostPID:                       hostPID,
		SecurityContext:               podSecurity,
		Volumes:                       volumes,
		Containers: []corev1.Container{{
			Name:            containerName,
			Image:           service.Image,
			ImagePullPolicy: pullPolicy,
			SecurityContext: containerSecurity,
			VolumeMounts:    mounts,
			Env:             env,
			ReadinessProbe:  probe,
			Command:         literalContainerCommand(service.Entrypoint),
			Args:            literalContainerCommand(service.Command),
		}},
	}, diagnostics, nil
}

func attachOwnershipInit(deployment *appsv1.Deployment, service types.ServiceConfig, init OwnershipInit) error {
	var target string
	for _, volume := range service.Volumes {
		if volume.Type == "bind" && volume.Source == init.Source {
			target = volume.Target
		}
	}
	var volumeName string
	for _, mount := range deployment.Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.MountPath == target {
			volumeName = mount.Name
		}
	}
	if volumeName == "" {
		return fmt.Errorf("ownership initializer claim mount not found")
	}
	root := int64(0)
	allowEscalation := false
	readOnlyRoot := true
	deployment.Spec.Template.Spec.InitContainers = append(deployment.Spec.Template.Spec.InitContainers, corev1.Container{
		Name: "initialize-volume-ownership", Image: init.Image,
		Command:      []string{"chown", fmt.Sprintf("%d:%d", init.UID, init.GID), "/claim"},
		VolumeMounts: []corev1.VolumeMount{{Name: volumeName, MountPath: "/claim"}},
		SecurityContext: &corev1.SecurityContext{
			RunAsUser:                &root,
			RunAsGroup:               &root,
			AllowPrivilegeEscalation: &allowEscalation,
			ReadOnlyRootFilesystem:   &readOnlyRoot,
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  []corev1.Capability{"CHOWN"},
			},
		},
	})
	return nil
}

func configureDeployment(name string, deployment *appsv1.Deployment, service types.ServiceConfig, rollout rolloutPlan, device devicepolicy.Plan, resources corev1.ResourceRequirements, recreate, tokenMount bool) ([]diagnostic.Diagnostic, error) {
	path := "services." + name
	var diagnostics []diagnostic.Diagnostic
	pod := &deployment.Spec.Template.Spec
	if rollout.strategy.Type != "" {
		deployment.Spec.Strategy = rollout.strategy
		deployment.Spec.MinReadySeconds = rollout.minReadySeconds
		if rollout.rolling && pod.Containers[0].ReadinessProbe == nil {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "availability", Path: path + ".labels", Message: "rolling update has no Compose healthcheck; Kubernetes considers a started container ready, so application availability is not proven before the old Pod is removed"})
		}
	}
	// Compose does not inject Kubernetes' SERVICE_PORT=tcp://... variables.
	// They can collide with image configuration (e.g. SEARXNG_PORT).
	serviceLinks := false
	pod.EnableServiceLinks = &serviceLinks
	pod.AutomountServiceAccountToken = &tokenMount
	diagnostics = append(diagnostics, device.Diagnostics...)
	if device.Resource.Name != "" {
		quantity := *resource.NewQuantity(device.Resource.Quantity, resource.DecimalSI)
		key := corev1.ResourceName(device.Resource.Name)
		pod.Containers[0].Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{key: quantity}, Limits: corev1.ResourceList{key: quantity.DeepCopy()},
		}
	}
	mergeResources(&pod.Containers[0].Resources, resources)
	if service.NetworkMode == "host" {
		pod.HostNetwork = true
		pod.DNSPolicy = corev1.DNSClusterFirstWithHostNet
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".network_mode", Message: "explicitly acknowledged host networking shares the scheduled node's interfaces and listeners; ports may be reachable directly on the node and collide with other workloads, including rolling replacements; ordinary Cilium Pod isolation/grants are not assumed; ClusterFirstWithHostNet retains Kubernetes Service DNS rather than Docker DNS; admission, LAN discovery, node placement and host firewall policy require independent validation; no privilege or scheduling changes are inferred"})
	}
	if recreate && rollout.strategy.Type != "" {
		return nil, fmt.Errorf("--recreate-service conflicts with konverter.rollout.strategy for service %s", name)
	}
	if recreate || deployment.Spec.Strategy.Type == "" {
		deployment.Spec.Strategy.Type = appsv1.RecreateDeploymentStrategyType
	}
	if deployment.Spec.Strategy.Type == appsv1.RecreateDeploymentStrategyType {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "availability", Path: path, Message: "Recreate rollout avoids overlapping replacement pods during updates but causes downtime; this does not provide database clustering or protection against external writers"})
	}
	return diagnostics, nil
}
