// Package conversion translates normalized Compose projects without filesystem,
// CLI, output-file or Kubernetes-client dependencies.
package conversion

import (
	"fmt"
	"maps"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

// Convert translates a normalized project using default conversion options.
func Convert(project *types.Project) (Result, error) {
	return ConvertWithOptions(project, Options{})
}

// ConvertWithOptions returns resources and diagnostics without performing I/O.
// Inputs are treated as read-only; any error returns an empty Result.
func ConvertWithOptions(project *types.Project, options Options) (Result, error) {
	publishMode, mode, err := validateConversionOptions(options)
	if err != nil {
		return Result{}, err
	}
	if project == nil || project.Name == "" || len(project.Services) == 0 {
		return Result{}, fmt.Errorf("a named Compose project with at least one service is required")
	}
	options.InitServices = conventionalInitServices(project, options.InitServices)
	resources, err := planResources(project, options.Resources)
	if err != nil {
		return Result{}, err
	}
	if err := validateSecretEnvironment(project, options.SecretEnvironment); err != nil {
		return Result{}, err
	}
	if options.Input != nil && len(options.Input.WorkloadOverrides) != 0 {
		options.WorkloadOverrides = maps.Clone(options.WorkloadOverrides)
		if options.WorkloadOverrides == nil {
			options.WorkloadOverrides = map[string]WorkloadOverride{}
		}
		for name, override := range options.Input.WorkloadOverrides {
			if _, exists := options.WorkloadOverrides[name]; exists {
				return Result{}, fmt.Errorf("service %s: duplicate workload override declarations", name)
			}
			options.WorkloadOverrides[name] = override
		}
	}
	for _, name := range sortedStrings(options.RequireForwardAuth) {
		host := options.RequireForwardAuth[name]
		service, exists := project.Services[name]
		if !exists || len(validation.IsDNS1123Subdomain(host)) != 0 || !strings.Contains(host, ".") {
			return Result{}, fmt.Errorf("requireForwardAuth requires an existing service and exact DNS hostname")
		}
		// Restore the Compose chain only for a known trial downgrade. Never
		// silently discard a different middleware or mutate input metadata.
		override := options.WorkloadOverrides[name]
		if len(override.RouterMiddlewares) > 0 {
			override.RouterMiddlewares = maps.Clone(override.RouterMiddlewares)
			for router, middleware := range override.RouterMiddlewares {
				if middleware != "localaccess@file" || service.Labels["traefik.http.routers."+router+".middlewares"] != "localaccess-authentik@file" {
					return Result{}, fmt.Errorf("requireForwardAuth conflicts with an unrecognized middleware override")
				}
				override.RouterMiddlewares[router] = "localaccess-authentik@file"
			}
			options.WorkloadOverrides = maps.Clone(options.WorkloadOverrides)
			options.WorkloadOverrides[name] = override
		}
	}
	var overrideDiagnostics []diagnostic.Diagnostic
	project, options.Input, overrideDiagnostics, err = applyWorkloadOverrides(project, options.Input, options.WorkloadOverrides)
	if err != nil {
		return Result{}, err
	}
	devicePlans, err := planServiceDevices(project, options)
	if err != nil {
		return Result{}, err
	}
	var omitted []diagnostic.Diagnostic
	if options.AllowUnsupported {
		project, omitted = omitUnsupportedProject(project, len(options.InitServices) > 0 || options.DependencyPolicy == "app-retry")
	}
	// Protect callers that supply a project directly, rather than through Load.
	if err := checkProject(project, options); err != nil {
		return Result{}, err
	}
	if err := validateSecretMappings(project, options.SecretMappings); err != nil {
		return Result{}, err
	}
	dependencies, err := planDependencies(project, options)
	if err != nil {
		return Result{}, err
	}
	recreate, err := planRecreateServices(project, options.RecreateServices, dependencies.Selected)
	if err != nil {
		return Result{}, err
	}
	namespace := kubeName(project.Name)
	if options.Namespace != "" {
		if len(validation.IsDNS1123Label(options.Namespace)) != 0 {
			return Result{}, fmt.Errorf("explicit namespace must be a valid Kubernetes DNS label")
		}
		namespace = options.Namespace
	}
	nfs, err := planNFS(project, options.NFSInventory, namespace, options.Input, options.Storage.HostPaths)
	if err != nil {
		return Result{}, err
	}
	options.Storage, err = autoBindClaims(project, options.Storage, nfs.claims)
	if err != nil {
		return Result{}, err
	}
	ownershipInits, err := planOwnershipInits(project, options.Storage, dependencies.Selected)
	if err != nil {
		return Result{}, err
	}
	if len(ownershipInits) > 0 && len(options.InitServices) > 0 {
		return Result{}, fmt.Errorf("ownership initializers cannot be combined with selected Compose initializers")
	}
	bindClaims, err := planBindClaims(project, options.Storage.BindClaims, nfs.claims, options.Input)
	if err != nil {
		return Result{}, err
	}
	claims, claimDiagnostics, err := generatedClaims(project, options, namespace)
	if err != nil {
		return Result{}, err
	}
	configurations, err := buildConfigPlan(project, options.Input, namespace)
	if err != nil {
		return Result{}, err
	}
	networks, err := buildNetworkPlan(project, options, namespace, dependencies)
	if err != nil {
		return Result{}, err
	}
	result := Result{Diagnostics: []diagnostic.Diagnostic{{
		Code: "approximation", Path: "networks.default",
		Message: "services without explicit Compose networks or network_mode use pod networking; no implicit Service, Compose DNS alias or default-network policy is generated",
	}}}
	if mode == "none" {
		result.Diagnostics = []diagnostic.Diagnostic{{Code: "approximation", Path: "networks", Message: "--network-policy=none: using pod networking; no Docker network attachments, isolation, aliases, network labels or Cilium policies are generated; review existing cluster policies and Traefik reachability"}}
	}
	result.Objects = append(result.Objects, &corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: metav1.ObjectMeta{Name: namespace, Labels: labels(namespace, namespace)},
	})
	for _, destination := range sortedStrings(options.IngressFrom) {
		ns, name, ok := strings.Cut(destination, "/")
		service, exists := project.Services[name]
		if !ok || ns != namespace || !exists || dependencies.Selected[name] || mode != "cilium" || service.NetworkMode != "" || len(networks.Labels[name]) == 0 {
			return Result{}, fmt.Errorf("ingressFrom requires a local namespace/service with named Cilium networking, not an initializer")
		}
		policy, err := destinationIngress(namespace, name, service.Expose, options.IngressFrom[destination])
		if err != nil {
			return Result{}, err
		}
		result.Objects = append(result.Objects, policy)
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: "ingressFrom." + destination,
			Message: "destination-owned ingress is additive; verify caller namespace and workload labels, other policies and database authentication"})
	}
	for _, cm := range configurations.Objects {
		result.Objects = append(result.Objects, cm)
	}
	result.Diagnostics = append(result.Diagnostics, configurations.Diagnostics...)
	for _, claim := range claims {
		result.Objects = append(result.Objects, claim)
	}
	result.Objects = append(result.Objects, nfs.objects...)
	result.Diagnostics = append(result.Diagnostics, claimDiagnostics...)
	result.Diagnostics = append(result.Diagnostics, omitted...)
	result.Diagnostics = append(result.Diagnostics, overrideDiagnostics...)
	result.Diagnostics = append(result.Diagnostics, networks.Diagnostics...)
	result.Diagnostics = append(result.Diagnostics, dependencies.Diagnostics...)
	if options.Input != nil {
		result.Diagnostics = append(result.Diagnostics, options.Input.Diagnostics...)
	}
	usedNames := map[string]string{}
	usedExposureNames := exposureNames{
		services: map[string]bool{}, routes: map[string]bool{}, publishedPorts: map[string]bool{},
	}
	deployments := map[string]*appsv1.Deployment{}
	for _, name := range project.ServiceNames() {
		service := project.Services[name]
		path := "services." + name
		settings, serviceDiagnostics, err := validateService(name, service, dependencies.Selected[name])
		if err != nil {
			return Result{}, err
		}
		result.Diagnostics = append(result.Diagnostics, serviceDiagnostics...)
		resourceName := kubeName(name)
		if previous, exists := usedNames[resourceName]; exists {
			return Result{}, diagnostic.Diagnostic{Code: "name-collision", Path: path, Message: fmt.Sprintf("generated name conflicts with service %q; rename one of these services", previous)}
		}
		usedNames[resourceName] = name
		selectors := map[string]string{"app.kubernetes.io/name": namespace, "app.kubernetes.io/instance": resourceName}
		replicas := int32(1)
		podLabels := labels(namespace, resourceName)
		for key, value := range networks.Labels[name] {
			podLabels[key] = value
		}
		pod, podDiagnostics, err := buildServicePod(name, service, settings.pullPolicy, options, configurations.References[name], bindClaims)
		if err != nil {
			return Result{}, err
		}
		result.Diagnostics = append(result.Diagnostics, podDiagnostics...)
		deployment := &appsv1.Deployment{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: metav1.ObjectMeta{Name: resourceName, Namespace: namespace, Labels: labels(namespace, resourceName)},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Selector: &metav1.LabelSelector{MatchLabels: selectors},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
					Spec:       pod,
				},
			},
		}
		if init, ok := ownershipInits[name]; ok {
			if err := attachOwnershipInit(deployment, service, init); err != nil {
				return Result{}, err
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: path + ".volumes", Message: "explicit ownership initializer runs as root with CHOWN capability against only the selected claim root on every Pod start; use only a new, exclusively owned PVC and verify admission and ownership"})
		}
		deploymentDiagnostics, err := configureDeployment(name, deployment, service, settings.rollout, devicePlans[name], resources[name], recreate[name], options.AutomountServiceAccountToken)
		if err != nil {
			return Result{}, err
		}
		result.Diagnostics = append(result.Diagnostics, deploymentDiagnostics...)
		deployments[name] = deployment
		if dependencies.Selected[name] {
			if _, protected := options.RequireForwardAuth[name]; protected {
				return Result{}, fmt.Errorf("requireForwardAuth cannot select an initializer")
			}
			continue
		}
		result.Objects = append(result.Objects, deployment)
		domain := project.Environment["MYDOMAIN"]
		if options.Input != nil {
			if env, exists := options.Input.Environment[name]; exists {
				domain = env["MYDOMAIN"]
			}
		}
		exposure, err := buildServiceExposure(name, service, deployment, domain, len(networks.Labels[name]) > 0, options, publishMode, usedExposureNames)
		if err != nil {
			return Result{}, err
		}
		result.Objects = append(result.Objects, exposure.Objects...)
		result.Diagnostics = append(result.Diagnostics, exposure.Diagnostics...)
	}
	if err := attachInitContainers(dependencies, deployments); err != nil {
		return Result{}, err
	}
	accessObjects, err := attachServiceAccess(deployments, namespace, options)
	if err != nil {
		return Result{}, err
	}
	result.Objects = append(result.Objects, accessObjects...)
	if options.Input != nil {
		addRelayConfig := func(cm *corev1.ConfigMap) error {
			for _, object := range result.Objects {
				if existing, ok := object.(*corev1.ConfigMap); ok {
					if existing.Namespace == namespace && existing.Name == cm.Name {
						return fmt.Errorf("generated log relay ConfigMap name collision")
					}
				}
			}
			result.Objects = append(result.Objects, cm)
			return nil
		}
		for _, name := range sortedStrings(options.Input.LogFiles) {
			deployment := deployments[name]
			if deployment == nil || dependencies.Selected[name] || !options.Input.LogRelayRoot[name] || options.Input.LogRelayDisabled[name] {
				return Result{}, fmt.Errorf("log relay requires an existing non-initializer service and explicit root approval")
			}
			cm, err := attachLogRelay(namespace, name, deployment, options.Input.LogFiles[name])
			if err != nil {
				return Result{}, err
			}
			if err := addRelayConfig(cm); err != nil {
				return Result{}, err
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{
				Code: "security", Path: "services." + name + ".logging",
				Message: "explicit file relay runs as UID 0 without capabilities, reads dedicated PVCs read-only and shares Pod networking; review volume contents and permissions, network policy, privacy and possible delivery gaps",
			})
		}
		for _, name := range sortedStrings(options.Input.LogRelayDisabled) {
			if !options.Input.LogRelayDisabled[name] || deployments[name] == nil || dependencies.Selected[name] || options.Input.LogRelayRoot[name] {
				return Result{}, fmt.Errorf("disabled log relay requires an existing non-initializer service without active relay settings")
			}
			if err := addRelayConfig(relayConfigMap(namespace, name)); err != nil {
				return Result{}, err
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{
				Code: "application-logging", Path: "services." + name + ".logging",
				Message: "file relay disabled; an inert ConfigMap remains for ownership continuity; no file collection or state volume is generated",
			})
		}
	}
	if options.AutomountServiceAccountToken {
		for _, name := range sortedStrings(deployments) {
			if err := validateServiceAccountMounts(name, deployments[name].Spec.Template.Spec); err != nil {
				return Result{}, err
			}
		}
	}
	message := "automatic Kubernetes API-token mounting is disabled; no service account or RBAC is created; use --automount-service-account-token only when API credentials are required"
	if options.AutomountServiceAccountToken {
		message = "automatic Kubernetes API-token mounting explicitly enabled for all generated Pods, including their initializers; the namespace default service account and existing RBAC apply; no permissions are created"
	}
	if len(options.Access) > 0 {
		message = "explicit per-service accounts and read-only RBAC generated; tokens are mounted only for selected services that opt in; cluster-scoped grants apply across namespaces; network access and effective permissions require independent validation"
	}
	result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "security", Path: "kubernetes.serviceAccount", Message: message})
	result.Objects = append(result.Objects, networks.Objects...)
	return result, nil
}

func planServiceDevices(project *types.Project, options Options) (map[string]devicepolicy.Plan, error) {
	devicePlans := map[string]devicepolicy.Plan{}
	for _, name := range project.ServiceNames() {
		declared := false
		if options.Input != nil {
			declared = options.Input.DeviceDeclarations[name]
		}
		plan, err := options.Devices.PlanService(name, project.Services[name], declared)
		if err != nil {
			return nil, err
		}
		devicePlans[name] = plan
	}
	return devicePlans, nil
}

func planRecreateServices(project *types.Project, names []string, selected map[string]bool) (map[string]bool, error) {
	recreate := map[string]bool{}
	for _, name := range names {
		if _, exists := project.Services[name]; !exists || recreate[name] || selected[name] {
			return nil, fmt.Errorf("--recreate-service must uniquely select a normal service: %s", name)
		}
		recreate[name] = true
	}
	return recreate, nil
}
