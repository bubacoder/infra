package compose

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
)

var interpolatedPrivilege = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*((:-|:\?|-|\?)[^$}]*)?\}$`)

// This is a capability gate, not a replacement Compose parser. compose-go still
// performs schema validation, interpolation, command parsing and normalization.
func checkInput(content []byte, allowPodNetworking bool) error {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return fmt.Errorf("parse Compose YAML: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "document", Message: "use a single Compose document; overrides are not supported yet"}
	}
	for _, key := range sortedKeys(root) {
		if strings.HasPrefix(key, "x-") {
			continue
		}
		switch key {
		case "name", "version", "services":
		case "volumes":
			definitions, _ := root[key].(map[string]any)
			for name, value := range definitions {
				definition, _ := value.(map[string]any)
				for field := range definition {
					if field == "driver" && definition[field] == "local" {
						continue
					}
					if field != "name" && field != "external" && !strings.HasPrefix(field, "x-") {
						return unsupported("volumes." + name + "." + field)
					}
				}
			}
		case "secrets":
			definitions, _ := root[key].(map[string]any)
			for name, value := range definitions {
				definition, _ := value.(map[string]any)
				for field := range definition {
					if field != "external" && field != "name" && !strings.HasPrefix(field, "x-") {
						return unsupported("secrets." + name + "." + field)
					}
				}
			}
		case "networks":
			if !allowPodNetworking {
				return networkOptIn("networks")
			}
			definitions, _ := root[key].(map[string]any)
			for _, name := range sortedKeys(definitions) {
				definition, _ := definitions[name].(map[string]any)
				for _, field := range sortedKeys(definition) {
					if field == "driver" && definition[field] == "bridge" {
						continue
					}
					if field != "name" && field != "external" && !strings.HasPrefix(field, "x-") {
						return unsupported("networks." + name + "." + field)
					}
				}
			}
		default:
			return unsupported(key)
		}
	}
	services, _ := root["services"].(map[string]any)
	for _, name := range sortedKeys(services) {
		service, _ := services[name].(map[string]any)
		for _, key := range sortedKeys(service) {
			if strings.HasPrefix(key, "x-") {
				continue
			}
			switch key {
			case "image", "container_name", "hostname", "command", "entrypoint", "restart", "stop_grace_period", "labels", "ports", "user", "group_add", "pid", "volumes", "environment", "healthcheck", "shm_size", "cap_add", "cap_drop", "secrets", "depends_on", "logging", "expose", "devices":
			case "privileged":
				if _, ok := service[key].(bool); !ok {
					value, ok := service[key].(string)
					if !ok || !interpolatedPrivilege.MatchString(value) {
						return fmt.Errorf("service %s: privileged must be a YAML boolean or a single interpolated boolean, never a quoted literal", name)
					}
				}
			case "security_opt":
				if err := checkSecurityOptions(service[key], name, true); err != nil {
					return err
				}
			case "pull_policy":
				if err := checkPullPolicy(service[key], name, true); err != nil {
					return err
				}
			case "network_mode":
				if err := checkNetworkMode(service[key], name, true); err != nil {
					return err
				}
			case "tmpfs":
				if err := checkTmpfs(service[key], name, true); err != nil {
					return err
				}
			case "networks":
				if !allowPodNetworking {
					return networkOptIn("services." + name + ".networks")
				}
				networks, _ := service[key].(map[string]any)
				for _, networkName := range sortedKeys(networks) {
					settings, _ := networks[networkName].(map[string]any)
					if len(settings) != 0 {
						return unsupported("services." + name + ".networks." + networkName)
					}
				}
			default:
				return unsupported("services." + name + "." + key)
			}
		}
		if err := checkLongTmpfs(service, name, true); err != nil {
			return err
		}
		if err := rejectLegacyKonverterLabels(service["labels"], name); err != nil {
			return err
		}
	}
	return nil
}

func checkNetworkMode(value any, name string, allowInterpolation bool) error {
	if value == nil {
		return nil
	}
	mode, ok := value.(string)
	if ok && (mode == "none" || mode == "host" || (allowInterpolation && strings.Contains(mode, "$"))) {
		return nil
	}
	return unsupported("services." + name + ".network_mode")
}

// Keep unknown security options outside referenced-file loading, including after
// explicit interpolation. The normalized engine independently validates callers.
func checkSecurityOptions(value any, name string, allowInterpolation bool) error {
	if value == nil {
		return nil
	}
	options, ok := value.([]any)
	if !ok {
		return unsupported("services." + name + ".security_opt")
	}
	var literals []string
	for _, value := range options {
		option, ok := value.(string)
		if !ok {
			return unsupported("services." + name + ".security_opt")
		}
		if allowInterpolation && strings.Contains(option, "$") {
			continue
		}
		literals = append(literals, option)
	}
	if _, err := projectinput.ParseSecurityOptions(literals); err != nil {
		return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".security_opt", Message: err.Error()}
	}
	return nil
}

func checkPullPolicy(value any, name string, allowInterpolation bool) error {
	if value == nil {
		return nil
	}
	policy, ok := value.(string)
	if ok && (policy == "always" || policy == "never" || policy == "missing" || (allowInterpolation && strings.Contains(policy, "$"))) {
		return nil
	}
	return unsupported("services." + name + ".pull_policy")
}

func checkTmpfs(value any, name string, allowInterpolation bool) error {
	if value == nil {
		return nil
	}
	var values []any
	switch value := value.(type) {
	case string:
		values = []any{value}
	case []any:
		values = value
	default:
		return unsupported("services." + name + ".tmpfs")
	}
	seen := map[string]bool{}
	for _, value := range values {
		entry, ok := value.(string)
		if !ok {
			return unsupported("services." + name + ".tmpfs")
		}
		if allowInterpolation && strings.Contains(entry, "$") {
			continue
		}
		target, _, err := projectinput.ParseTmpfs(entry)
		if err != nil {
			return diagnostic.Diagnostic{Code: "unsupported", Path: "services." + name + ".tmpfs", Message: err.Error()}
		}
		if seen[target] {
			return diagnostic.Diagnostic{Code: "invalid", Path: "services." + name + ".tmpfs", Message: "duplicate tmpfs targets are unsupported; duplicates must not be hidden by Compose normalization"}
		}
		seen[target] = true
	}
	return nil
}

func networkOptIn(path string) error {
	return diagnostic.Diagnostic{Code: "unsupported", Path: path, Message: "Docker network isolation is not translated in this mode; explicitly choose --network-policy=cilium for membership policies or --network-policy=none for pod networking without generated isolation"}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func unsupported(path string) error {
	return diagnostic.Diagnostic{Code: "unsupported", Path: path, Message: "not supported by Konverter; remove this setting or use a supported alternative"}
}
