package conversion

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"

	"github.com/compose-spec/compose-go/v2/types"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
)

func checkProject(project *types.Project, options Options) error {
	if len(project.DisabledServices) != 0 || len(project.Profiles) != 0 || len(project.Jobs) != 0 || len(project.DisabledJobs) != 0 || len(project.Configs) != 0 || len(project.Models) != 0 {
		return fmt.Errorf("unsupported project resources or profiles; remove these settings or use supported alternatives")
	}
	for _, volume := range project.Volumes {
		if volume.Driver == "local" {
			volume.Driver = ""
		}
		volume.Name = ""
		volume.External = false
		volume.Extensions = nil
		if !reflect.DeepEqual(volume, types.VolumeConfig{}) {
			return fmt.Errorf("named volume driver options are unsupported; optional PVC generation requires explicit storage configuration")
		}
	}
	for name, network := range project.Networks {
		if networkMode(options) == "reject" {
			if name != "default" || !reflect.DeepEqual(network, types.NetworkConfig{Name: project.Name + "_default"}) {
				return networkOptIn("networks")
			}
			continue
		}
		if network.Driver == "bridge" {
			network.Driver = ""
		}
		network.Name = ""
		network.External = false
		network.Extensions = nil
		if !reflect.DeepEqual(network, types.NetworkConfig{}) {
			return fmt.Errorf("unsupported network options; --network-policy=none accepts only simple name/external network declarations")
		}
	}
	for _, name := range project.ServiceNames() {
		service := project.Services[name]
		if err := validateNetworkMode(name, service, options); err != nil {
			return err
		}
		encoded, err := json.Marshal(service)
		if err != nil {
			return err
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			return err
		}
		keys := make([]string, 0, len(fields))
		for key := range fields {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			switch key {
			case "image", "pull_policy", "container_name", "hostname", "command", "entrypoint", "restart", "stop_grace_period", "labels", "ports", "user", "group_add", "security_opt", "privileged", "pid", "volumes", "tmpfs", "environment", "healthcheck", "shm_size", "cap_add", "cap_drop", "secrets", "depends_on", "logging", "expose", "extra_hosts", "cpu_shares", "ulimits", "pids_limit", "devices":
			case "networks":
				if networkMode(options) == "reject" && (len(service.Networks) != 1 || service.Networks["default"] != nil) {
					return networkOptIn("services." + name + ".networks")
				}
				for _, network := range service.Networks {
					if network != nil && !reflect.DeepEqual(*network, types.ServiceNetworkConfig{}) {
						return fmt.Errorf("unsupported service network options; aliases and static addressing are not translated")
					}
				}
			case "network_mode":
				// Validated independently, including direct normalized callers.
			default:
				return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + "." + key, Message: "not translated by the Go conversion engine"}
			}
		}
	}
	return nil
}

func networkOptIn(path string) error {
	return diagnostic.Diagnostic{Code: "unsupported", Path: path, Message: "Docker network isolation is not translated yet; explicitly choose --network-policy=none to use pod networking without generated isolation"}
}
