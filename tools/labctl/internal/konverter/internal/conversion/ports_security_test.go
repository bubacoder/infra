package conversion

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestNodePortTranslation(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}, WorkloadSpec: types.WorkloadSpec{Ports: []types.ServicePortConfig{{Target: 80, Published: "30080", Protocol: "tcp"}, {Target: 443, Published: "30443", Protocol: "tcp"}}}})
	result, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"})
	if err != nil {
		t.Fatal(err)
	}
	service := result.Objects[2].(*corev1.Service)
	if service.Spec.Type != corev1.ServiceTypeNodePort || service.Spec.Ports[0].Name != "tcp-30080" || service.Spec.Ports[1].Name != "tcp-30443" || service.Spec.Ports[0].Port != 30080 || service.Spec.Ports[0].TargetPort.IntVal != 80 {
		t.Fatal("incorrect NodePort mapping")
	}
	project.Services["other"] = project.Services["worker"]
	if _, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"}); err == nil {
		t.Fatal("duplicate published ports across workloads must fail")
	}
}

func TestNodePortRejectsLossyMappings(t *testing.T) {
	for _, port := range []types.ServicePortConfig{{Target: 80, Published: "80"}, {Target: 80, Published: "30080", Protocol: "sctp"}, {Target: 80, Published: "80", Protocol: "udp"}, {Target: 80, Published: "30080", HostIP: "127.0.0.1"}, {Target: 0, Published: "30080"}} {
		project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "nginx:stable"}, WorkloadSpec: types.WorkloadSpec{Ports: []types.ServicePortConfig{port}}})
		if _, err := ConvertWithOptions(project, Options{PublishMode: "nodeport"}); err == nil {
			t.Fatalf("unsupported port mapping should fail: %+v", port)
		}
	}
}

func TestSecurityTranslation(t *testing.T) {
	project := projectWith(types.ServiceConfig{ContainerSpec: types.ContainerSpec{Image: "busybox:1.37", User: "1000:1001", Privileged: true, Pid: "host"}})
	result, err := Convert(project)
	if err != nil {
		t.Fatal(err)
	}
	pod := result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec
	sc := pod.Containers[0].SecurityContext
	if !pod.HostPID || sc == nil || *sc.RunAsUser != 1000 || *sc.RunAsGroup != 1001 || !*sc.Privileged {
		t.Fatal("security settings were not preserved")
	}
	for _, user := range []string{"username", "1000:group", "-1", "9223372036854775808"} {
		service := project.Services["worker"]
		service.User = user
		project.Services["worker"] = service
		if _, err := Convert(project); err == nil {
			t.Fatal("unsupported user context must not be dropped")
		}
	}
	service := project.Services["worker"]
	service.User = "4294967294:4294967294"
	project.Services["worker"] = service
	result, err = Convert(project)
	if err != nil || *result.Objects[1].(*appsv1.Deployment).Spec.Template.Spec.Containers[0].SecurityContext.RunAsUser != 4294967294 {
		t.Fatal("valid high numeric IDs must not be arbitrarily restricted to signed 32-bit values")
	}
}
