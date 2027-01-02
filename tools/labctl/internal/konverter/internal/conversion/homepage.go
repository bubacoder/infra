package conversion

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/compose-spec/compose-go/v2/types"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	klabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

func withoutHomepageLabels(labels types.Labels) types.Labels {
	out := types.Labels{}
	for key, value := range labels {
		if !strings.HasPrefix(strings.ToLower(key), "homepage.") {
			out[key] = value
		}
	}
	return out
}

func homepageURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery {
		return nil, fmt.Errorf("Homepage URLs require HTTP(S), a host, and no credentials or query string")
	}
	if len(validation.IsDNS1123Subdomain(strings.ToLower(u.Hostname()))) != 0 {
		return nil, fmt.Errorf("Homepage URL host must be a valid DNS hostname")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid Homepage URL port")
		}
	}
	return u, nil
}

// Discovery accepts positive literal Host rules joined by OR. Other expressions
// may constrain when the link actually reaches the service.
func homepageRouteHosts(rule string) ([]string, error) {
	var hosts []string
	for _, clause := range strings.Split(rule, "||") {
		clause = strings.TrimSpace(clause)
		match := hostMatcher.FindStringSubmatch(clause)
		if len(match) == 0 || clause != match[0] {
			return nil, fmt.Errorf("Homepage discovery requires positive literal Host(...) rules, optionally joined by ||")
		}
		for _, argument := range strings.Split(match[1], ",") {
			host, err := strconv.Unquote(strings.TrimSpace(argument))
			host = strings.ToLower(host)
			if err != nil || len(validation.IsDNS1123Subdomain(host)) != 0 {
				return nil, fmt.Errorf("invalid Homepage route hostname")
			}
			hosts = append(hosts, host)
		}
	}
	return hosts, nil
}

func homepageAnnotations(service string, labels types.Labels, routes []traefikRoute, selector map[string]string) (int, map[string]string, []diagnostic.Diagnostic, error) {
	path := "services." + service + ".labels"
	invalid := func(message string) (int, map[string]string, []diagnostic.Diagnostic, error) {
		return -1, nil, nil, diagnostic.Diagnostic{Code: "invalid-homepage", Path: path, Message: message}
	}
	values := map[string]string{}
	widget, docker := false, false
	for _, key := range sortedStrings(labels) {
		canonical := strings.ToLower(key)
		if !strings.HasPrefix(canonical, "homepage.") {
			continue
		}
		field := strings.TrimPrefix(canonical, "homepage.")
		if _, exists := values[field]; exists {
			return invalid("duplicate case-insensitive Homepage label")
		}
		values[field] = labels[key]
	}
	if len(values) == 0 {
		return -1, nil, nil, nil
	}
	var diagnostics []diagnostic.Diagnostic
	annotations := map[string]string{}
	for _, field := range sortedStrings(values) {
		value := values[field]
		if strings.HasPrefix(field, "widget.") {
			widget = true
			continue
		}
		switch field {
		case "server", "container":
			docker = true
			continue
		case "name", "group", "description", "icon", "href", "weight", "instance", "show":
		default:
			return invalid("unsupported Homepage label; no arbitrary annotation passthrough")
		}
		if strings.Contains(value, "{{") || strings.Contains(value, "}}") || strings.ContainsAny(value, "\x00\r\n\t") {
			return invalid("Homepage metadata cannot contain runtime substitution templates or control characters")
		}
		if field == "show" {
			if value != "true" && value != "false" {
				return invalid("homepage.show must be true or false")
			}
			continue
		}
		if field == "weight" {
			if _, err := strconv.ParseInt(value, 10, 32); err != nil {
				return invalid("homepage.weight must be an integer in the signed 32-bit range")
			}
		}
		if field == "icon" {
			if strings.HasPrefix(value, "//") {
				return invalid("protocol-relative Homepage icon URLs are unsupported")
			}
			if strings.Contains(value, ":") {
				if _, err := homepageURL(value); err != nil {
					return invalid("Homepage icon URLs must be HTTP(S) without credentials or query strings")
				}
			}
		}
		annotations["gethomepage.dev/"+field] = value
	}
	if widget {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "homepage-widget-omitted", Path: path,
			Message: "Homepage widget labels are intentionally omitted from discovery annotations; widget settings can contain credentials or request destinations and require separately reviewed Homepage configuration"})
	}
	if docker {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "homepage-docker-omitted", Path: path,
			Message: "Docker server/container references are omitted; Kubernetes pod status uses the generated workload selector"})
	}
	if values["show"] == "false" {
		return -1, nil, diagnostics, nil
	}
	if len(routes) == 0 {
		diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "homepage-discovery-unavailable", Path: path,
			Message: "Homepage labels have no generated IngressRoute; route-based discovery cannot preserve this dashboard entry; no standalone discovery resource is inferred"})
		return -1, nil, diagnostics, nil
	}
	if strings.TrimSpace(values["name"]) == "" || strings.TrimSpace(values["group"]) == "" {
		return invalid("Homepage route discovery requires nonempty name and group labels")
	}
	href, err := homepageURL(values["href"])
	if err != nil {
		return invalid(err.Error())
	}
	selected := -1
	for i, route := range routes {
		hosts, err := homepageRouteHosts(route.rule)
		if err != nil {
			return invalid(err.Error())
		}
		for _, host := range hosts {
			if host == strings.ToLower(href.Hostname()) {
				if selected != -1 && selected != i {
					return invalid("Homepage href matches multiple routes; route mapping is ambiguous")
				}
				selected = i
			}
		}
	}
	if selected == -1 {
		return invalid("Homepage href host does not match a generated route")
	}
	annotations["gethomepage.dev/enabled"] = "true"
	annotations["gethomepage.dev/pod-selector"] = klabels.SelectorFromSet(selector).String()
	if len(apivalidation.ValidateAnnotations(annotations, field.NewPath("metadata", "annotations"))) != 0 {
		return invalid("Homepage discovery annotations exceed Kubernetes metadata limits")
	}
	diagnostics = append(diagnostics, diagnostic.Diagnostic{Code: "homepage-discovery", Path: path,
		Message: "existing Homepage labels generate discovery annotations on one matching IngressRoute; pod status uses the exact workload selector; cluster access, Homepage configuration, route reachability and metadata privacy require separate validation"})
	return selected, annotations, diagnostics, nil
}
