package conversion

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	corev1 "k8s.io/api/core/v1"
)

// This optional isolated test runs only on a developer-provided Docker daemon.
func TestLogRelaySyntheticRuntime(t *testing.T) {
	if os.Getenv("KONVERTER_SYNTHETIC_DOCKER") != "1" {
		t.Skip("set KONVERTER_SYNTHETIC_DOCKER=1 for the isolated container test")
	}
	dir := t.TempDir()
	logs, state, config := filepath.Join(dir, "logs"), filepath.Join(dir, "state"), filepath.Join(dir, "config")
	for _, p := range []string{logs, state, config} {
		if err := os.Mkdir(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	// The host-side fixture is owned by the test user; Kubernetes emptyDir is
	// root-owned. Allow the capability-dropped root process to write this fixture.
	if err := os.Chmod(state, 0777); err != nil {
		t.Fatal(err)
	}
	no := false
	pod := corev1.PodSpec{AutomountServiceAccountToken: &no,
		Volumes: []corev1.Volume{{Name: "logs", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "logs"},
		}}},
		Containers: []corev1.Container{{Name: "app", VolumeMounts: []corev1.VolumeMount{{Name: "logs", MountPath: "/logs"}}}},
	}
	cm, err := buildLogRelay("test", "app", &pod, []projectinput.LogFileSource{
		{Name: "events", Mount: "/logs", Include: "events.log", Dedicated: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "fluent-bit.conf"), []byte(cm.Data["fluent-bit.conf"]), 0644); err != nil {
		t.Fatal(err)
	}
	logfile := filepath.Join(logs, "events.log")
	if err := os.WriteFile(logfile, []byte("historical-marker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	name := hashedName("konverter-log-test", dir, 63)
	cmd := exec.Command("docker", "run", "--rm", "--name", name,
		"--network", "none", "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--user", "0:0",
		"--mount", "type=bind,src="+logs+",dst=/relay-source-0,readonly",
		"--mount", "type=bind,src="+config+",dst=/relay-config,readonly",
		"--mount", "type=bind,src="+state+",dst=/relay-state",
		logRelayImage, "-c", "/relay-config/fluent-bit.conf")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "stop", "-t", "3", name).Run() })
	time.Sleep(6 * time.Second)
	f, err := os.OpenFile(logfile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("synthetic-live-marker\n")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	time.Sleep(6 * time.Second)
	if err := os.Rename(logfile, logfile+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logfile, nil, 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	f, err = os.OpenFile(logfile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("rotated-live-marker\nmalformed-marker-\xff\n")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	time.Sleep(6 * time.Second)
	if err := os.WriteFile(logfile, nil, 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	f, err = os.OpenFile(logfile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("copytruncate-marker\n" + strings.Repeat("x", 300000) + "\nafter-long-marker\n")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	time.Sleep(6 * time.Second)
	if err := os.Remove(logfile); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(config, "symlink-target.log")
	if err := os.WriteFile(secret, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/relay-config/symlink-target.log", logfile); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := os.WriteFile(secret, []byte("symlink-leak-marker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := os.Remove(logfile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logfile, nil, 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := os.WriteFile(logfile, []byte("before-restart-marker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := exec.Command("docker", "stop", "-t", "3", name).Run(); err != nil {
		_ = cmd.Wait()
		t.Fatalf("stop failed: %v: %s", err, output.String())
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("relay failed: %v: %s", err, output.String())
	}
	got := output.String()
	if strings.Contains(got, "historical-marker") || strings.Contains(got, "symlink-leak-marker") ||
		!strings.Contains(got, "synthetic-live-marker") || !strings.Contains(got, "rotated-live-marker") ||
		!strings.Contains(got, "malformed-marker") || !strings.Contains(got, "copytruncate-marker") ||
		!strings.Contains(got, "after-long-marker") {
		t.Fatalf("unexpected relay output: %s", got)
	}
	for _, line := range bytes.Split(output.Bytes(), []byte("\n")) {
		if bytes.Contains(line, []byte("-marker")) && (!utf8.Valid(line) || !json.Valid(line)) {
			t.Fatal("relay output is not valid UTF-8 JSON")
		}
	}
	if !strings.Contains(got, "before-restart-marker") {
		t.Fatal("event before restart was not observed")
	}
	restart := exec.Command("docker", cmd.Args[1:]...)
	var restarted bytes.Buffer
	restart.Stdout = &restarted
	restart.Stderr = &restarted
	if err := restart.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	f, err = os.OpenFile(logfile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("after-restart-marker\n")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	time.Sleep(6 * time.Second)
	if err := exec.Command("docker", "stop", "-t", "3", name).Run(); err != nil {
		_ = restart.Wait()
		t.Fatalf("restart stop failed: %v: %s", err, restarted.String())
	}
	if err := restart.Wait(); err != nil {
		t.Fatalf("restart failed: %v: %s", err, restarted.String())
	}
	if strings.Contains(restarted.String(), "before-restart-marker") ||
		!strings.Contains(restarted.String(), "after-restart-marker") {
		t.Fatalf("unexpected restart output: %s", restarted.String())
	}
	if err := os.Remove(logfile); err != nil {
		t.Fatal(err)
	}
	newState := filepath.Join(dir, "replacement-state")
	if err := os.Mkdir(newState, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(newState, 0777); err != nil {
		t.Fatal(err)
	}
	args := append([]string(nil), cmd.Args[1:]...)
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], "src="+state+",", "src="+newState+",")
	}
	replacement := exec.Command("docker", args...)
	var replaced bytes.Buffer
	replacement.Stdout = &replaced
	replacement.Stderr = &replaced
	if err := replacement.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := os.WriteFile(logfile, []byte("before-discovery-marker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	f, err = os.OpenFile(logfile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("after-discovery-marker\n")); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	time.Sleep(6 * time.Second)
	if err := exec.Command("docker", "stop", "-t", "3", name).Run(); err != nil {
		_ = replacement.Wait()
		t.Fatalf("replacement stop failed: %v: %s", err, replaced.String())
	}
	if err := replacement.Wait(); err != nil {
		t.Fatalf("replacement failed: %v: %s", err, replaced.String())
	}
	if strings.Contains(replaced.String(), "before-discovery-marker") ||
		!strings.Contains(replaced.String(), "after-discovery-marker") {
		t.Fatalf("unexpected replacement output: %s", replaced.String())
	}
}
