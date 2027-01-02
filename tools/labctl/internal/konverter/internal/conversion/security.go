package conversion

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
)

func security(service types.ServiceConfig, name string, explicit bool) (*corev1.SecurityContext, bool, []diagnostic.Diagnostic, error) {
	sc := &corev1.SecurityContext{}
	var diagnostics []diagnostic.Diagnostic
	if len(service.CapAdd)+len(service.CapDrop) > 0 {
		allowed := " ALL AUDIT_CONTROL AUDIT_READ AUDIT_WRITE BLOCK_SUSPEND BPF CHECKPOINT_RESTORE CHOWN DAC_OVERRIDE DAC_READ_SEARCH FOWNER FSETID IPC_LOCK IPC_OWNER KILL LEASE LINUX_IMMUTABLE MAC_ADMIN MAC_OVERRIDE MKNOD NET_ADMIN NET_BIND_SERVICE NET_BROADCAST NET_RAW PERFMON SETFCAP SETGID SETPCAP SETUID SYS_ADMIN SYS_BOOT SYS_CHROOT SYS_MODULE SYS_NICE SYS_PACCT SYS_PTRACE SYS_RAWIO SYS_RESOURCE SYS_TIME SYS_TTY_CONFIG SYSLOG WAKE_ALARM "
		known := map[string]bool{}
		for _, value := range strings.Fields(allowed) {
			known[value] = true
		}
		sc.Capabilities = &corev1.Capabilities{}
		for _, group := range []struct {
			values []string
			target *[]corev1.Capability
		}{{service.CapAdd, &sc.Capabilities.Add}, {service.CapDrop, &sc.Capabilities.Drop}} {
			seen := map[string]bool{}
			for _, value := range group.values {
				if !known[value] || seen[value] {
					return nil, false, nil, fmt.Errorf("service %s: capabilities must be unique uppercase Linux capability names without CAP_ prefix", name)
				}
				seen[value] = true
				*group.target = append(*group.target, corev1.Capability(value))
			}
		}
		if len(service.CapAdd) > 0 {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: "services." + name + ".cap_add", Message: "explicit Linux capabilities are requested; cluster admission and runtime support must permit them; none are added implicitly"})
		}
	}
	path := "services." + name + ".security_opt"
	options, err := projectinput.ParseSecurityOptions(service.SecurityOpt)
	if err != nil {
		return nil, false, nil, diagnostic.Diagnostic{Code: "unsupported", Path: path, Message: err.Error()}
	}
	if options.NoNewPrivileges {
		if service.Privileged {
			return nil, false, nil, diagnostic.Diagnostic{Code: "invalid", Path: path, Message: "no-new-privileges cannot be combined with privileged mode"}
		}
		for _, capability := range service.CapAdd {
			if capability == "SYS_ADMIN" || capability == "ALL" {
				return nil, false, nil, diagnostic.Diagnostic{Code: "invalid", Path: path, Message: "no-new-privileges cannot be combined with cap_add SYS_ADMIN or ALL, including combinations with cap_drop"}
			}
		}
		allow := false
		sc.AllowPrivilegeEscalation = &allow
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: path, Message: "explicit no-new-privileges blocks exec-based privilege escalation; it does not drop current capabilities or change UID/GID; seccomp/AppArmor profiles are controlled separately"})
	}
	if options.SeccompUnconfined {
		sc.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: path, Message: "explicit seccomp Unconfined disables syscall filtering by this profile for this container only; admission/runtime must permit it; no privilege, capabilities or other security settings are inferred; runtime behavior is not validated by conversion"})
	}
	if options.AppArmorUnconfined {
		sc.AppArmorProfile = &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: path, Message: "explicit AppArmor Unconfined disables AppArmor profile confinement for this container only; structured AppArmor fields require Kubernetes 1.30+ with feature support enabled (stable in 1.31+) and admission/runtime acceptance; no privilege, capabilities or other security settings are inferred; runtime behavior is not validated by conversion"})
	}
	if service.User != "" {
		parts := strings.Split(service.User, ":")
		if len(parts) > 2 {
			return nil, false, nil, fmt.Errorf("service %s: user must be numeric UID[:GID]", name)
		}
		for i, part := range parts {
			if part == "" {
				return nil, false, nil, fmt.Errorf("service %s: empty UID/GID component", name)
			}
			value, err := strconv.ParseUint(part, 10, 63)
			if err != nil {
				return nil, false, nil, fmt.Errorf("service %s: user requires nonnegative int64 UID[:GID]; named users/groups cannot be translated", name)
			}
			n := int64(value)
			if i == 0 {
				sc.RunAsUser = &n
			} else {
				sc.RunAsGroup = &n
			}
		}
		if *sc.RunAsUser == 0 {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: "services." + name + ".user", Message: "workload explicitly runs as root"})
		}
	}
	if service.Privileged || explicit {
		value := service.Privileged
		sc.Privileged = &value
	}
	if service.Privileged {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: "services." + name + ".privileged", Message: "explicit privileged mode requires appropriate PodSecurity admission and grants broad node access"})
	}
	if service.Pid != "" && service.Pid != "host" {
		return nil, false, nil, fmt.Errorf("service %s: only pid: host is translated; shared container/service PID namespaces are unsupported", name)
	}
	if service.Pid == "host" {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "security", Path: "services." + name + ".pid", Message: "hostPID exposes host processes and requires appropriate PodSecurity admission"})
	}
	if sc.RunAsUser == nil && sc.RunAsGroup == nil && sc.Privileged == nil && sc.Capabilities == nil && sc.AllowPrivilegeEscalation == nil && sc.SeccompProfile == nil && sc.AppArmorProfile == nil {
		sc = nil
	}
	return sc, service.Pid == "host", diagnostics, nil
}

func supplementalGroups(service types.ServiceConfig, name string) (*corev1.PodSecurityContext, error) {
	if len(service.GroupAdd) == 0 {
		return nil, nil
	}
	invalid := func() error {
		return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".group_add", Message: "group_add requires unique nonnegative int64 decimal group IDs; named, empty, signed and out-of-range values are unsupported"}
	}
	policy := corev1.SupplementalGroupsPolicyStrict
	context := &corev1.PodSecurityContext{SupplementalGroupsPolicy: &policy}
	seen := map[uint64]bool{}
	for _, group := range service.GroupAdd {
		for _, character := range group {
			if character < '0' || character > '9' {
				return nil, invalid()
			}
		}
		number, err := strconv.ParseUint(group, 10, 63)
		if err != nil || seen[number] {
			return nil, invalid()
		}
		seen[number] = true
		context.SupplementalGroups = append(context.SupplementalGroups, int64(number))
	}
	return context, nil
}
