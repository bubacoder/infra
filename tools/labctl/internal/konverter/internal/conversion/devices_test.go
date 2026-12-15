package conversion

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/devicepolicy"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func renderDeviceOptions(mode string) devicepolicy.Options {
	return devicepolicy.Options{Policy: mode, Profiles: map[string]devicepolicy.Profile{
		"amd-render-shared": {Sharing: "shared", Mappings: []devicepolicy.Mapping{{Source: "/dev/dri/renderD128", Target: "/dev/dri/renderD128", Permissions: "rwm"}}, Resource: devicepolicy.Resource{Name: "example.com/amd-render-shared", Quantity: 1}},
	}}
}

func deviceService() types.ServiceConfig {
	return types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", Labels: types.Labels{devicepolicy.Label: "amd-render-shared"}, Devices: []types.DeviceMapping{{Source: "/dev/dri/renderD128", Target: "/dev/dri/renderD128", Permissions: "rwm"}}}}
}

func TestDeviceProfileFixture(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, mode := range []string{"enabled", "disabled"} {
			devices := renderDeviceOptions(mode)
			bundle, err := compose.LoadBundle(context.Background(), compose.Options{Filename: "../../testdata/go/device-profile.yaml", Devices: devices, AllowUnsupported: partial})
			if err != nil {
				t.Fatal(err)
			}
			options := Options{Devices: devices, Input: &bundle.Metadata, AllowUnsupported: partial}
			result, err := ConvertWithOptions(bundle.Project, options)
			if err != nil {
				t.Fatal(err)
			}
			found, warnings := false, 0
			for _, d := range result.Diagnostics {
				if d.Path == "services.renderer.devices" {
					warnings++
				}
			}
			for _, obj := range result.Objects {
				if deployment, ok := obj.(*appsv1.Deployment); ok {
					found = true
					pod := deployment.Spec.Template.Spec
					container := pod.Containers[0]
					if len(pod.Volumes) != 0 || len(container.VolumeDevices) != 0 || len(container.VolumeMounts) != 0 || container.SecurityContext != nil || pod.HostPID || pod.HostNetwork || !reflect.DeepEqual(pod.SecurityContext.SupplementalGroups, []int64{10001}) {
						t.Fatal("device profile inferred access or changed explicit groups")
					}
					quantity := container.Resources.Limits[corev1.ResourceName("example.com/amd-render-shared")]
					request := container.Resources.Requests[corev1.ResourceName("example.com/amd-render-shared")]
					if mode == "enabled" && (quantity.Value() != 1 || request.Value() != 1 || len(container.Resources.Limits) != 1 || len(container.Resources.Requests) != 1) {
						t.Fatal("missing exact device request/limit")
					}
					if mode == "disabled" && !reflect.DeepEqual(container.Resources, corev1.ResourceRequirements{}) {
						t.Fatal("disabled mode generated resource requests")
					}
				}
			}
			if !found || warnings != 1 {
				t.Fatal("expected one device diagnostic per declaring service")
			}
			again, err := ConvertWithOptions(bundle.Project, options)
			if err != nil || !reflect.DeepEqual(result, again) || bundle.Project.Services["renderer"].Labels[devicepolicy.Label] != "amd-render-shared" {
				t.Fatal("conversion must be deterministic without input mutation")
			}
		}
	}
}

func TestDeviceProfilesCannotBeBypassed(t *testing.T) {
	for _, partial := range []bool{false, true} {
		for _, mode := range []string{"reject", "disabled", "enabled"} {
			for _, mutate := range []func(*types.ServiceConfig){
				func(s *types.ServiceConfig) { s.Labels[devicepolicy.Label] = "unknown" },
				func(s *types.ServiceConfig) { s.Labels[devicepolicy.Label] = "malformed label" },
				func(s *types.ServiceConfig) { s.Labels["Konverter.Device-Profile"] = "amd-render-shared" },
				func(s *types.ServiceConfig) { s.Devices = nil },
			} {
				s := deviceService()
				mutate(&s)
				if _, err := ConvertWithOptions(projectWith(s), Options{Devices: renderDeviceOptions(mode), AllowUnsupported: partial}); err == nil {
					t.Fatalf("invalid profile was bypassed in mode %s", mode)
				}
			}
		}
		for _, mutate := range []func(*types.ServiceConfig){
			func(s *types.ServiceConfig) { s.Labels = nil },
			func(s *types.ServiceConfig) { s.Devices[0].Source = "/dev/dri/renderD129" },
			func(s *types.ServiceConfig) { s.Devices[0].Target = "/dev/dri/renderD129" },
			func(s *types.ServiceConfig) { s.Devices[0].Permissions = "rw" },
			func(s *types.ServiceConfig) { s.Devices = append(s.Devices, s.Devices[0]) },
			func(s *types.ServiceConfig) { s.Devices[0].Source = "vendor.example/device=all" },
		} {
			s := deviceService()
			mutate(&s)
			if _, err := ConvertWithOptions(projectWith(s), Options{Devices: renderDeviceOptions("enabled"), AllowUnsupported: partial}); err == nil {
				t.Fatal("mismatched or missing profile accepted")
			}
		}
		if _, err := ConvertWithOptions(projectWith(deviceService()), Options{AllowUnsupported: partial}); err == nil {
			t.Fatal("default policy must reject devices even in partial mode")
		}
	}
}

func TestDeviceRequestsRemainContainerLocalForInitializers(t *testing.T) {
	for _, target := range []string{"prepare", "worker"} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1"}, WorkloadSpec: types.WorkloadSpec{DependsOn: types.DependsOnConfig{"prepare": {Condition: types.ServiceConditionCompletedSuccessfully, Required: true}}}})
		project.Services["prepare"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic:1", Command: types.ShellCommand{"true"}}}
		s := project.Services[target]
		s.Devices, s.Labels = deviceService().Devices, deviceService().Labels
		project.Services[target] = s
		result, err := ConvertWithOptions(project, Options{Devices: renderDeviceOptions("enabled"), InitServices: []string{"prepare"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, obj := range result.Objects {
			if d, ok := obj.(*appsv1.Deployment); ok {
				pod := d.Spec.Template.Spec
				if len(pod.InitContainers) != 1 || (len(pod.InitContainers[0].Resources.Limits) == 1) != (target == "prepare") || (len(pod.Containers[0].Resources.Limits) == 1) != (target == "worker") {
					t.Fatal("device resource leaked between initializer and application")
				}
			}
		}
	}
}

func TestDisabledDevicePolicyPreservesExplicitSecurityAndInput(t *testing.T) {
	s := deviceService()
	s.Privileged = true
	s.CapAdd = []string{"SYS_ADMIN"}
	s.GroupAdd = []string{"10001"}
	project := projectWith(s)
	before, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ConvertWithOptions(project, Options{Devices: renderDeviceOptions("disabled")})
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, s.Labels = nil, nil
	baseline, err := ConvertWithOptions(projectWith(s), Options{Devices: renderDeviceOptions("disabled")})
	if err != nil || !reflect.DeepEqual(result.Objects, baseline.Objects) {
		t.Fatal("disabled policy changed non-device security or resources")
	}
	after, err := json.Marshal(project)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("device planning mutated normalized input")
	}
}

func TestGroupedDeviceProfileUsesConfiguredQuantityNotPathCount(t *testing.T) {
	options := renderDeviceOptions("enabled")
	profile := options.Profiles["amd-render-shared"]
	profile.Mappings = append(profile.Mappings, devicepolicy.Mapping{Source: "/dev/kfd", Target: "/dev/kfd", Permissions: "rw"})
	options.Profiles["amd-render-shared"] = profile
	s := deviceService()
	s.Devices = append(s.Devices, types.DeviceMapping{Source: "/dev/kfd", Target: "/dev/kfd", Permissions: "wr"})
	project := projectWith(s)
	project.Services["cpu"] = types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "example.invalid/synthetic-cpu:1"}}
	result, err := ConvertWithOptions(project, Options{Devices: options})
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range result.Objects {
		if d, ok := obj.(*appsv1.Deployment); ok {
			resources := d.Spec.Template.Spec.Containers[0].Resources
			if d.Name == "cpu" && !reflect.DeepEqual(resources, corev1.ResourceRequirements{}) {
				t.Fatal("profile leaked to CPU-only sibling")
			}
			if d.Name == "worker" {
				quantity := resources.Limits[corev1.ResourceName("example.com/amd-render-shared")]
				if quantity.Value() != 1 {
					t.Fatal("multiple device paths must not invent multiple resource units")
				}
			}
		}
	}
}
