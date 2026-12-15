package projectinput

import "github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"

// ExtraHostsOmission is shared by raw loading and direct normalized conversion.
// It intentionally contains neither hostnames nor address values from the input.
func ExtraHostsOmission(service string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + service + ".extra_hosts", Message: "extra_hosts omitted: Docker hosts-file entries, including host-gateway, are not translated; no hostAliases, DNS rewrite or network access grant is generated; configure dependency endpoints explicitly"}
}

// CPUSharesOmission makes the resource-sharing approximation explicit without
// inventing Kubernetes resource quantities from a relative Docker weight.
func CPUSharesOmission(service string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + service + ".cpu_shares", Message: "cpu_shares omitted: Docker relative CPU weight is not preserved; no Kubernetes CPU requests or limits are inferred; cluster defaults and admission policy determine effective CPU allocation"}
}

// UlimitsOmission defers process-limit handling without changing the runtime.
func UlimitsOmission(service string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + service + ".ulimits", Message: "ulimits omitted: Compose process limits, including nofile, are not preserved; no Kubernetes limits, privileges or runtime configuration are inferred; effective limits depend on the container runtime; applications may exhaust file descriptors or other resources"}
}

// PidsLimitOmission does not turn a service limit into node-wide kubelet policy.
func PidsLimitOmission(service string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{Code: "unsupported-omitted", Path: "services." + service + ".pids_limit", Message: "pids_limit omitted: the Compose per-container process/task cap is not preserved; no Pod limit or kubelet configuration is inferred; effective PID limits depend on runtime and node policy, and kubelet podPidsLimit applies to the whole Pod"}
}
