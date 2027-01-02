package conversion

import (
	"strings"
	"testing"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	corev1 "k8s.io/api/core/v1"
)

func TestBuildLogRelay(t *testing.T) {
	no := false
	pod := corev1.PodSpec{
		AutomountServiceAccountToken: &no,
		Volumes: []corev1.Volume{{Name: "logs", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: "logs",
			},
		}}},
		Containers: []corev1.Container{{Name: "app", VolumeMounts: []corev1.VolumeMount{
			{Name: "logs", MountPath: "/logs"},
		}}},
	}
	source := []projectinput.LogFileSource{{Name: "events", Mount: "/logs", Include: "events.log", Dedicated: true}}
	cm, err := buildLogRelay("test", "app", &pod, source)
	if err != nil {
		t.Fatal(err)
	}
	if len(pod.Containers) != 2 || len(pod.Volumes) != 3 {
		t.Fatal("relay resources missing")
	}
	relay := pod.Containers[1]
	if relay.Image != logRelayImage || !relay.VolumeMounts[2].ReadOnly ||
		*relay.SecurityContext.RunAsUser != 0 ||
		*relay.SecurityContext.AllowPrivilegeEscalation ||
		!*relay.SecurityContext.ReadOnlyRootFilesystem ||
		len(relay.SecurityContext.Capabilities.Drop) != 1 {
		t.Fatal("relay security settings missing")
	}
	cfg := cm.Data["fluent-bit.conf"]
	for _, expected := range []string{"Path /relay-source-0/events.log", "DB /relay-state/0.db", "Format json_lines", "Read_from_Head Off"} {
		if !strings.Contains(cfg, expected) {
			t.Fatalf("configuration missing %q", expected)
		}
	}
}

func TestLogRelayRejectsUnsafeInputs(t *testing.T) {
	no, yes := false, true
	base := corev1.PodSpec{
		AutomountServiceAccountToken: &no,
		Volumes: []corev1.Volume{{Name: "logs", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "logs"},
		}}},
		Containers: []corev1.Container{{Name: "app", VolumeMounts: []corev1.VolumeMount{
			{Name: "logs", MountPath: "/logs"},
		}}},
	}
	source := projectinput.LogFileSource{Name: "events", Mount: "/logs", Include: "events.log", Dedicated: true}
	tests := map[string]func(*corev1.PodSpec, *projectinput.LogFileSource){
		"token": func(p *corev1.PodSpec, _ *projectinput.LogFileSource) { p.AutomountServiceAccountToken = &yes },
		"subpath": func(p *corev1.PodSpec, _ *projectinput.LogFileSource) {
			p.Containers[0].VolumeMounts[0].SubPath = "data"
		},
		"hostpath": func(p *corev1.PodSpec, _ *projectinput.LogFileSource) {
			p.Volumes[0].VolumeSource = corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/tmp"}}
		},
		"missing":   func(_ *corev1.PodSpec, s *projectinput.LogFileSource) { s.Mount = "/missing" },
		"shared":    func(_ *corev1.PodSpec, s *projectinput.LogFileSource) { s.Dedicated = false },
		"wildcard":  func(_ *corev1.PodSpec, s *projectinput.LogFileSource) { s.Include = "*.log" },
		"injection": func(_ *corev1.PodSpec, s *projectinput.LogFileSource) { s.Include = "x.log\n[OUTPUT]" },
		"init": func(p *corev1.PodSpec, _ *projectinput.LogFileSource) {
			p.InitContainers = []corev1.Container{{Name: "init"}}
		},
		"second-app": func(p *corev1.PodSpec, _ *projectinput.LogFileSource) {
			p.Containers = append(p.Containers, corev1.Container{Name: "other"})
		},
	}
	for name, modify := range tests {
		t.Run(name, func(t *testing.T) {
			pod := *base.DeepCopy()
			current := source
			modify(&pod, &current)
			before := pod.DeepCopy()
			if _, err := buildLogRelay("test", "app", &pod, []projectinput.LogFileSource{current}); err == nil {
				t.Fatal("unsafe relay was accepted")
			}
			if len(pod.Volumes) != len(before.Volumes) || len(pod.Containers) != len(before.Containers) {
				t.Fatal("failed generation mutated the Pod")
			}
		})
	}
}
