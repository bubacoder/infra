package conversion

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/compose"
	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	klabels "k8s.io/apimachinery/pkg/labels"
)

func homepageProject(t *testing.T) *types.Project {
	t.Helper()
	p, err := compose.Load(context.Background(), compose.Options{Filename: "../../testdata/go/homepage-discovery/compose.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHomepageDiscovery(t *testing.T) {
	p := homepageProject(t)
	before := p.Services["web"].Labels["homepage.href"]
	r, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil || !reflect.DeepEqual(r, second) {
		t.Fatal("nondeterministic discovery")
	}
	var podLabels map[string]string
	var route *ingressRoute
	for _, o := range r.Objects {
		switch o := o.(type) {
		case *appsv1.Deployment:
			podLabels = o.Spec.Template.Labels
		case *ingressRoute:
			route = o
		}
	}
	if route == nil || route.Annotations["gethomepage.dev/enabled"] != "true" || route.Annotations["gethomepage.dev/name"] != "Web test" {
		t.Fatal("discovery metadata missing")
	}
	s, err := klabels.Parse(route.Annotations["gethomepage.dev/pod-selector"])
	if err != nil || !s.Matches(klabels.Set(podLabels)) || s.Matches(klabels.Set{"app.kubernetes.io/name": "dashboard-test"}) {
		t.Fatal("pod selector is not exact")
	}
	if route.Spec.Routes[0].Middlewares[0].Name != "localaccess@file" {
		t.Fatal("route security changed")
	}
	if p.Services["web"].Labels["homepage.href"] != before {
		t.Fatal("input labels mutated")
	}
	for _, d := range r.Diagnostics {
		if d.Code == "untranslated-metadata" && strings.Contains(d.Message, "homepage.") {
			t.Fatal("stale untranslated diagnostic")
		}
	}
	r, err = Convert(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range r.Objects {
		if route, ok := o.(*ingressRoute); ok && len(route.Annotations) != 0 {
			t.Fatal("discovery applied without opt-in")
		}
	}
}

func TestHomepageNoRouteAndExplicitHide(t *testing.T) {
	for _, hide := range []bool{false, true} {
		p := homepageProject(t)
		l := p.Services["web"].Labels
		if hide {
			l["homepage.show"] = "false"
		} else {
			l["traefik.enable"] = "false"
		}
		r, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
		if err != nil {
			t.Fatal(err)
		}
		unavailable := false
		for _, d := range r.Diagnostics {
			unavailable = unavailable || d.Code == "homepage-discovery-unavailable"
		}
		if unavailable == hide {
			t.Fatal("incorrect no-route diagnostic")
		}
		for _, o := range r.Objects {
			if route, ok := o.(*ingressRoute); ok && len(route.Annotations) != 0 {
				t.Fatal("hidden/unrouted entry published")
			}
		}
	}
}

func TestHomepageUnlabelledServiceUnchanged(t *testing.T) {
	p := homepageProject(t)
	web := p.Services["web"]
	web.Labels = withoutHomepageLabels(web.Labels)
	p.Services["web"] = web
	before, err := Convert(p)
	if err != nil {
		t.Fatal(err)
	}
	after, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("unlabelled service changed")
	}
}

func TestHomepageRouteSelection(t *testing.T) {
	p := homepageProject(t)
	web := p.Services["web"]
	web.Labels["traefik.http.routers.other.rule"] = "Host(`other.example.invalid`)"
	p.Services["web"] = web
	r, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	annotated := 0
	for _, o := range r.Objects {
		if route, ok := o.(*ingressRoute); ok && len(route.Annotations) > 0 {
			annotated++
			if route.Spec.Routes[0].Match != "Host(`web.example.invalid`)" {
				t.Fatal("wrong route selected")
			}
		}
	}
	if annotated != 1 {
		t.Fatal("expected exactly one annotated route")
	}
}

func TestHomepageDiscoveryWithAlternativeHosts(t *testing.T) {
	p := homepageProject(t)
	rule := "Host(`www.web.example.invalid`) || Host(`web.example.invalid`)"
	p.Services["web"].Labels["traefik.http.routers.web.rule"] = rule
	result, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range result.Objects {
		if route, ok := object.(*ingressRoute); ok {
			if route.Spec.Routes[0].Match != rule || route.Annotations["gethomepage.dev/enabled"] != "true" {
				t.Fatal("expected discovery on the unchanged route")
			}
			return
		}
	}
	t.Fatal("expected IngressRoute")
}

func TestHomepageInvalidMetadata(t *testing.T) {
	for name, mutate := range map[string]func(types.Labels){
		"ambiguous":         func(l types.Labels) { l["traefik.http.routers.other.rule"] = l["traefik.http.routers.web.rule"] },
		"no-match":          func(l types.Labels) { l["homepage.href"] = "https://other.example.invalid/" },
		"credential-url":    func(l types.Labels) { l["homepage.href"] = "https://user:synthetic-password@web.example.invalid/" },
		"query-url":         func(l types.Labels) { l["homepage.href"] = "https://web.example.invalid/?key=synthetic-secret" },
		"invalid-url":       func(l types.Labels) { l["homepage.href"] = "javascript:alert(1)" },
		"template":          func(l types.Labels) { l["homepage.description"] = "{{HOMEPAGE_FILE_SYNTHETIC}}" },
		"duplicate":         func(l types.Labels) { l["Homepage.Name"] = "Duplicate" },
		"missing-href":      func(l types.Labels) { delete(l, "homepage.href") },
		"unknown":           func(l types.Labels) { l["homepage.arbitrary"] = "value" },
		"selector-override": func(l types.Labels) { l["homepage.pod-selector"] = "" },
		"negative-rule":     func(l types.Labels) { l["traefik.http.routers.web.rule"] = "!Host(`web.example.invalid`)" },
		"path-constraint":   func(l types.Labels) { l["traefik.http.routers.web.rule"] += " || Host(`other.example.invalid`) && Path(`/private`)" },
	} {
		t.Run(name, func(t *testing.T) {
			p := homepageProject(t)
			mutate(p.Services["web"].Labels)
			for _, partial := range []bool{false, true} {
				r, err := ConvertWithOptions(p, Options{HomepageDiscovery: true, AllowUnsupported: partial})
				if err == nil || len(r.Objects) != 0 {
					t.Fatal("invalid discovery must fail atomically")
				}
				if strings.Contains(err.Error(), "synthetic-password") || strings.Contains(err.Error(), "synthetic-secret") {
					t.Fatal("label value leaked in diagnostics")
				}
			}
		})
	}
}

func TestHomepageWidgetsAndDockerMetadataNotPublished(t *testing.T) {
	p := homepageProject(t)
	l := p.Services["web"].Labels
	l["homepage.widget.type"] = "test"
	l["homepage.widget.key"] = "synthetic-secret"
	l["homepage.server"] = "dockerproxy"
	l["homepage.container"] = "web"
	r, err := ConvertWithOptions(p, Options{HomepageDiscovery: true})
	if err != nil {
		t.Fatal(err)
	}
	warnedWidget, warnedDocker := false, false
	for _, d := range r.Diagnostics {
		warnedWidget = warnedWidget || d.Code == "homepage-widget-omitted"
		warnedDocker = warnedDocker || d.Code == "homepage-docker-omitted"
		if strings.Contains(d.Message, "synthetic-secret") {
			t.Fatal("widget credential in diagnostics")
		}
	}
	if !warnedWidget || !warnedDocker {
		t.Fatal("intentional omissions not diagnosed")
	}
	for _, o := range r.Objects {
		if route, ok := o.(*ingressRoute); ok {
			for key, value := range route.Annotations {
				if strings.Contains(key, "widget") || strings.Contains(value, "synthetic-secret") || strings.Contains(value, "dockerproxy") {
					t.Fatal("unsafe annotation")
				}
			}
		}
	}
}
