package conversion

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestLoadBalancerExternalTrafficPolicy(t *testing.T) {
	for _, policy := range []string{"", "Local", "Cluster"} {
		options := Options{}
		if policy != "" {
			options.LoadBalancer.ExternalTrafficPolicy = &policy
		}
		project := combinedPortProject()
		result, err := ConvertWithOptions(project, options)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, object := range result.Objects {
			if service, ok := object.(*corev1.Service); ok {
				found++
				want := corev1.ServiceExternalTrafficPolicy("")
				if service.Spec.Type == corev1.ServiceTypeLoadBalancer {
					want = corev1.ServiceExternalTrafficPolicy(policy)
				}
				if service.Spec.ExternalTrafficPolicy != want {
					t.Fatalf("wrong traffic policy on %s: %q", service.Name, service.Spec.ExternalTrafficPolicy)
				}
			}
		}
		if found != 2 {
			t.Fatal("missing Service split")
		}
		again, err := ConvertWithOptions(project, options)
		if err != nil || !reflect.DeepEqual(result, again) {
			t.Fatal("traffic-policy output is nondeterministic")
		}
	}
}

func TestLoadBalancerTrafficPolicyValidation(t *testing.T) {
	for _, policy := range []string{"", "local", "cluster", "Wrong", " Local"} {
		for _, partial := range []bool{false, true} {
			result, err := ConvertWithOptions(combinedPortProject(), Options{LoadBalancer: LoadBalancerOptions{ExternalTrafficPolicy: &policy}, AllowUnsupported: partial})
			if err == nil || len(result.Objects) != 0 {
				t.Fatalf("invalid traffic policy accepted: %q", policy)
			}
		}
	}
	policy := "Local"
	if result, err := ConvertWithOptions(combinedPortProject(), Options{PublishMode: "nodeport", LoadBalancer: LoadBalancerOptions{ExternalTrafficPolicy: &policy}}); err == nil || len(result.Objects) != 0 {
		t.Fatal("LoadBalancer setting ignored in NodePort mode")
	}
	if _, err := ConvertWithOptions(combinedPortProject(), Options{NetworkPolicy: "none", LoadBalancer: LoadBalancerOptions{ExternalTrafficPolicy: &policy}}); err != nil {
		t.Fatal("traffic policy alone must not require Cilium:", err)
	}
}
