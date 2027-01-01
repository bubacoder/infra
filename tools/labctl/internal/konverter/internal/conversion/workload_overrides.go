package conversion

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
)

// WorkloadOverride selects explicit Kubernetes-only deviations from Compose.
type WorkloadOverride = projectinput.WorkloadOverride

func applyWorkloadOverrides(project *types.Project, input *projectinput.Metadata, overrides map[string]WorkloadOverride) (*types.Project, *projectinput.Metadata, []diagnostic.Diagnostic, error) {
	if len(overrides) == 0 {
		return project, input, nil, nil
	}
	copyProject := *project
	copyProject.Services = maps.Clone(project.Services)
	var copyInput *projectinput.Metadata
	if input != nil {
		metadata := *input
		metadata.Configs = maps.Clone(input.Configs)
		if metadata.Configs == nil {
			metadata.Configs = map[string][]projectinput.ConfigMount{}
		}
		copyInput = &metadata
	}
	var diagnostics []diagnostic.Diagnostic
	for _, name := range sortedStrings(overrides) {
		override := overrides[name]
		service, exists := copyProject.Services[name]
		if !exists {
			return nil, nil, nil, fmt.Errorf("workload override references an unknown service")
		}
		if override.ReadinessCommand != nil && len(override.ReadinessCommand) == 0 {
			return nil, nil, nil, fmt.Errorf("readiness command must not be empty")
		}
		if http := override.ReadinessHTTP; http != nil {
			if override.ReadinessCommand != nil || service.HealthCheck != nil || service.NetworkMode != "" {
				return nil, nil, nil, fmt.Errorf("HTTP readiness requires ordinary Pod networking and no other healthcheck")
			}
			if http.Port < 1 || http.Port > 65535 || !path.IsAbs(http.Path) || path.Clean(http.Path) != http.Path ||
				strings.ContainsAny(http.Path, "?#\\% \t\r\n\x00") {
				return nil, nil, nil, fmt.Errorf("HTTP readiness requires a numeric port and clean absolute path")
			}
		}
		if len(override.OmitReadOnlyMounts) == 0 && len(override.OmitWritableMounts) == 0 && !override.OmitPublishedPorts && len(override.RouterMiddlewares) == 0 && len(override.OmitConnections) == 0 && len(override.ReadinessCommand) == 0 && override.ReadinessHTTP == nil && len(override.BindSources) == 0 {
			return nil, nil, nil, fmt.Errorf("workload override must select at least one change")
		}
		if len(override.ReadinessCommand) > 16 {
			return nil, nil, nil, fmt.Errorf("readiness command supports at most 16 arguments")
		}
		for _, arg := range override.ReadinessCommand {
			if arg == "" || len(arg) > 8192 || strings.ContainsRune(arg, '\x00') {
				return nil, nil, nil, fmt.Errorf("readiness command requires nonempty bounded arguments")
			}
		}
		if len(override.BindSources) > 0 {
			service.Volumes = slices.Clone(service.Volumes)
			remaining := maps.Clone(override.BindSources)
			env := map[string]string{}
			for key, value := range project.Environment {
				env[key] = value
			}
			if input != nil {
				for key, value := range input.Environment[name] {
					env[key] = value
				}
			}
			for i := range service.Volumes {
				volume := &service.Volumes[i]
				value, selected := remaining[volume.Target]
				if !selected {
					continue
				}
				if volume.Type != "bind" || volume.Source == "" || volume.Bind == nil {
					return nil, nil, nil, fmt.Errorf("bind source overrides require an existing bind volume")
				}
				source, err := expandBindSource(value, env)
				if err != nil {
					return nil, nil, nil, fmt.Errorf("service %s: %w", name, err)
				}
				volume.Source = source
				volume.Bind = &types.ServiceVolumeBind{CreateHostPath: false}
				diagnostics = append(diagnostics, diagnostic.Diagnostic{
					Code: "storage", Path: "services." + name + ".x-kubernetes.workload.bindSources",
					Message: "Kubernetes uses the explicit absolute bind source; verify the data exists on the node",
				})
				delete(remaining, volume.Target)
			}
			if len(remaining) > 0 {
				return nil, nil, nil, fmt.Errorf("bind source overrides must name existing unique targets")
			}
		}
		omit := map[string]bool{}
		for _, target := range override.OmitReadOnlyMounts {
			if !filepath.IsAbs(target) || filepath.Clean(target) != target || target == "/" || omit[target] {
				return nil, nil, nil, fmt.Errorf("mount omissions require unique clean absolute targets")
			}
			omit[target] = true
		}
		for _, target := range override.OmitWritableMounts {
			_, exists := omit[target]
			if !filepath.IsAbs(target) || filepath.Clean(target) != target || target == "/" || exists {
				return nil, nil, nil, fmt.Errorf("mount omissions require unique clean absolute targets")
			}
			omit[target] = false
		}
		indices := map[int]int{}
		matched := map[string]int{}
		var volumes []types.ServiceVolumeConfig
		for index, volume := range service.Volumes {
			if readOnly, selected := omit[volume.Target]; selected {
				if volume.Type != "bind" || !filepath.IsAbs(volume.Source) || volume.ReadOnly != readOnly {
					return nil, nil, nil, fmt.Errorf("mount omissions require explicit absolute binds with matching access")
				}
				matched[volume.Target]++
				continue
			}
			indices[index] = len(volumes)
			volumes = append(volumes, volume)
		}
		for target := range omit {
			if matched[target] != 1 {
				return nil, nil, nil, fmt.Errorf("each omitted mount must match exactly one bind")
			}
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "explicit-omission", Path: "services." + name + ".volumes", Message: "explicit Kubernetes-only override omits one bind; the application cannot access that data through this mount; application behavior or writes may change"})
		}
		if len(omit) > 0 {
			service.Volumes = volumes
			if copyInput != nil {
				var refs []projectinput.ConfigMount
				for _, ref := range input.Configs[name] {
					newIndex, ok := indices[ref.VolumeIndex]
					if !ok {
						return nil, nil, nil, fmt.Errorf("cannot omit a snapshotted configuration mount")
					}
					ref.VolumeIndex = newIndex
					refs = append(refs, ref)
				}
				copyInput.Configs[name] = refs
			}
		}
		if override.OmitPublishedPorts {
			if len(service.Ports) == 0 {
				return nil, nil, nil, fmt.Errorf("port omission requires published ports")
			}
			service.Ports = nil
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "explicit-omission", Path: "services." + name + ".ports", Message: "explicit Kubernetes-only override omits all published ports; direct host access and discovery are not preserved"})
		}
		if len(override.RouterMiddlewares) > 0 {
			service.Labels = maps.Clone(service.Labels)
			for _, router := range sortedStrings(override.RouterMiddlewares) {
				value := override.RouterMiddlewares[router]
				key := "traefik.http.routers." + router + ".middlewares"
				if router == "" || strings.Contains(router, ".") || value == "" {
					return nil, nil, nil, fmt.Errorf("router middleware override requires an existing router and nonempty value")
				}
				if _, exists := service.Labels[key]; !exists {
					return nil, nil, nil, fmt.Errorf("router middleware override must replace an existing middleware label")
				}
				service.Labels[key] = value
				diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: "services." + name + ".labels", Message: "explicit Kubernetes-only middleware override changes the route security boundary; verify the selected middleware exists and enforces the intended access"})
			}
		}
		if len(override.OmitConnections) > 0 {
			connections, _, err := extractConnections(name, withoutWorkloadOptInLabels(service.Labels))
			if err != nil {
				return nil, nil, nil, err
			}
			available := map[string]bool{}
			for _, connection := range connections {
				available[connection.id] = true
			}
			service.Labels = maps.Clone(service.Labels)
			seen := map[string]bool{}
			for _, id := range override.OmitConnections {
				if !available[id] || seen[id] {
					return nil, nil, nil, fmt.Errorf("connection omissions require unique existing connection IDs")
				}
				seen[id] = true
				for key := range service.Labels {
					lower := strings.ToLower(key)
					if lower == "konverter.connect."+id+".service" || lower == "konverter.connect."+id+".ports" {
						delete(service.Labels, key)
					}
				}
				diagnostics = append(diagnostics, diagnostic.Diagnostic{
					Code: "explicit-omission", Path: "services." + name + ".labels",
					Message: "selected cross-namespace connection is omitted; no network grant is generated",
				})
			}
		}
		copyProject.Services[name] = service
	}
	return &copyProject, copyInput, diagnostics, nil
}

func expandBindSource(value string, env map[string]string) (string, error) {
	if value == "" || len(value) > 4096 {
		return "", fmt.Errorf("bind source must be a nonempty bounded path")
	}
	missing := []string{}
	expanded := os.Expand(value, func(key string) string {
		if env[key] == "" {
			missing = append(missing, key)
		}
		return env[key]
	})
	if len(missing) > 0 || strings.Contains(expanded, "$") || !filepath.IsAbs(expanded) || filepath.Clean(expanded) != expanded {
		return "", fmt.Errorf("bind source must resolve to a clean absolute path")
	}
	return expanded, nil
}
