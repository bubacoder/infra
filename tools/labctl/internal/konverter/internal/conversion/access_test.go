package conversion

import (
	"reflect"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

func testAccess() map[string]ServiceAccess {
	return map[string]ServiceAccess{"web": {
		AutomountServiceAccountToken: true,
		Permissions: []AccessPermission{{Scope: "cluster", Rules: []AccessRule{{
			APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"},
		}}}},
	}}
}

func accessProject() *types.Project {
	return &types.Project{Name: "access-test", Services: types.Services{
		"web":   {Name: "web", ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}, Restart: "unless-stopped"},
		"other": {Name: "other", ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}, Restart: "unless-stopped"},
	}}
}

func TestDedicatedServiceAccess(t *testing.T) {
	for _, scope := range []string{"cluster", "namespace"} {
		t.Run(scope, func(t *testing.T) {
			access := testAccess()
			access["web"].Permissions[0].Scope = scope
			result, err := ConvertWithOptions(accessProject(), Options{Access: access})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, o := range result.Objects {
				switch o := o.(type) {
				case *corev1.ServiceAccount:
					count++
					if o.Namespace != "access-test" || *o.AutomountServiceAccountToken {
						t.Fatal("unsafe account defaults")
					}
				case *rbacv1.ClusterRole, *rbacv1.ClusterRoleBinding, *rbacv1.Role, *rbacv1.RoleBinding:
					count++
				case *appsv1.Deployment:
					p := o.Spec.Template.Spec
					if o.Name == "web" {
						if p.ServiceAccountName == "" || !*p.AutomountServiceAccountToken {
							t.Fatal("missing dedicated identity")
						}
					} else if p.ServiceAccountName != "" || *p.AutomountServiceAccountToken {
						t.Fatal("identity leaked to other service")
					}
				}
			}
			if count != 3 {
				t.Fatalf("got %d access objects", count)
			}
		})
	}
}

func TestAccessFailsClosed(t *testing.T) {
	for _, mutate := range []func(map[string]ServiceAccess){
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].Verbs = []string{"create"} },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].Resources = []string{"secrets"} },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].Resources = []string{"pods/proxy"} },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].Resources = []string{"*"} },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Scope = "other" },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].APIGroups = nil },
		func(a map[string]ServiceAccess) { a["web"].Permissions[0].Rules[0].ResourceNames = []string{"one"} },
		func(a map[string]ServiceAccess) { a["missing"] = a["web"] },
	} {
		a := testAccess()
		mutate(a)
		for _, partial := range []bool{false, true} {
			r, err := ConvertWithOptions(accessProject(), Options{Access: a, AllowUnsupported: partial})
			if err == nil || len(r.Objects) != 0 {
				t.Fatal("invalid access must fail atomically")
			}
		}
	}
}

func TestAccessDeterministicAndNamespaceSeparated(t *testing.T) {
	a, err := ConvertWithOptions(accessProject(), Options{Access: testAccess()})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ConvertWithOptions(accessProject(), Options{Access: testAccess()})
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("nondeterministic access conversion")
	}
	if accessName("one", "web") == accessName("two", "web") {
		t.Fatal("namespace identity collision")
	}
}

func TestAccessTokenAndInitializerBoundaries(t *testing.T) {
	if _, err := ConvertWithOptions(accessProject(), Options{Access: testAccess(), AutomountServiceAccountToken: true}); err == nil {
		t.Fatal("global token mode mixed with per-service access")
	}
	project := accessProject()
	web := project.Services["web"]
	web.Volumes = []types.ServiceVolumeConfig{{Type: "bind", Source: "/srv/cover", Target: "/run", ReadOnly: true}}
	project.Services["web"] = web
	if _, err := ConvertWithOptions(project, Options{Access: testAccess()}); err == nil {
		t.Fatal("token overlap accepted")
	}
	project = accessProject()
	other := project.Services["other"]
	other.Restart = "no"
	other.Command = types.ShellCommand{"true"}
	project.Services["other"] = other
	web = project.Services["web"]
	web.DependsOn = types.DependsOnConfig{"other": types.ServiceDependency{Condition: "service_completed_successfully", Required: true}}
	project.Services["web"] = web
	if _, err := ConvertWithOptions(project, Options{InitServices: []string{"other"}}); err != nil {
		t.Fatalf("initializer fixture must convert before access is added: %v", err)
	}
	if _, err := ConvertWithOptions(project, Options{Access: testAccess(), InitServices: []string{"other"}}); err == nil {
		t.Fatal("shared initializer identity accepted")
	}
	a := testAccess()
	a["other"] = a["web"]
	delete(a, "web")
	if _, err := ConvertWithOptions(project, Options{Access: a, InitServices: []string{"other"}}); err == nil {
		t.Fatal("access on initializer accepted")
	}
}
