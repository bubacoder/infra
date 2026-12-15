package devicepolicy

import (
	"testing"
)

func validProfile() Profile {
	return Profile{Sharing: "shared", Mappings: []Mapping{{Source: "/dev/dri/renderD128", Target: "/dev/dri/renderD128", Permissions: "rwm"}}, Resource: Resource{Name: "example.com/render", Quantity: 1}}
}

func TestProfileValidation(t *testing.T) {
	for _, change := range []func(*Profile){
		func(p *Profile) { p.Resource.Name = "cpu" },
		func(p *Profile) { p.Resource.Name = "kubernetes.io/gpu" },
		func(p *Profile) { p.Resource.Name = "node.kubernetes.io/gpu" },
		func(p *Profile) { p.Resource.Name = "k8s.io/gpu" },
		func(p *Profile) { p.Resource.Name = "requests.example.com/gpu" },
		func(p *Profile) { p.Resource.Quantity = 0 },
		func(p *Profile) { p.Resource.Quantity = -1 },
		func(p *Profile) { p.Sharing = "automatic" },
		func(p *Profile) { p.Mappings = nil },
		func(p *Profile) { p.Mappings[0].Source = "/dev" },
		func(p *Profile) { p.Mappings[0].Source = "/dev/dri/*" },
		func(p *Profile) { p.Mappings[0].Source = "/dev/dri/../renderD128" },
		func(p *Profile) { p.Mappings[0].Target = "/etc/private" },
		func(p *Profile) { p.Mappings[0].Permissions = "rrw" },
		func(p *Profile) { p.Mappings[0].Permissions = "" },
		func(p *Profile) { p.Mappings[0].Permissions = "rwx" },
		func(p *Profile) { p.Mappings = append(p.Mappings, p.Mappings[0]) },
		func(p *Profile) { m := p.Mappings[0]; m.Permissions = "rw"; p.Mappings = append(p.Mappings, m) },
		func(p *Profile) {
			m := p.Mappings[0]
			m.Source = "/dev/dri/renderD129"
			p.Mappings = append(p.Mappings, m)
		},
	} {
		p := validProfile()
		change(&p)
		if err := (Options{Policy: "enabled", Profiles: map[string]Profile{"render": p}}).Validate(); err == nil {
			t.Fatalf("invalid profile accepted: %#v", p)
		}
	}
	for _, sharing := range []string{"shared", "exclusive"} {
		p := validProfile()
		p.Sharing = sharing
		if err := (Options{Profiles: map[string]Profile{"render": p}}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Options{Profiles: map[string]Profile{"Invalid": validProfile()}}).Validate(); err == nil {
		t.Fatal("invalid profile name accepted")
	}
	if err := (Options{Policy: "auto"}).Validate(); err == nil {
		t.Fatal("invalid policy accepted")
	}
}
