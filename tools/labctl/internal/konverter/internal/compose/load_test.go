package compose

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCompose(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "filename.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadNamingAndCommands(t *testing.T) {
	for _, name := range []string{"", "name: explicit\n"} {
		t.Run(name, func(t *testing.T) {
			path := writeCompose(t, name+"services:\n  worker:\n    image: busybox:1.37\n    command: 'echo \"hello world\"'\n")
			project, err := Load(context.Background(), Options{Filename: path})
			if err != nil {
				t.Fatal(err)
			}
			want := "filename"
			if name != "" {
				want = "explicit"
			}
			if project.Name != want || strings.Join(project.Services["worker"].Command, "|") != "echo|hello world" {
				t.Fatalf("unexpected normalized project: name=%s command=%q", project.Name, project.Services["worker"].Command)
			}
		})
	}
}

func TestExplicitEnvironment(t *testing.T) {
	t.Setenv("TAG", "ambient-must-not-leak")
	path := writeCompose(t, "services:\n  worker:\n    image: busybox:${TAG:-1.37}\n    command: ['echo', '${MESSAGE:?provide MESSAGE}', '$$HOME']\n")
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".env"), []byte("TAG=dotenv-must-not-leak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, env := range []map[string]string{nil, {"MESSAGE": ""}} {
		if _, err := Load(context.Background(), Options{Filename: path, Environment: env}); err == nil {
			t.Fatal("required interpolation must reject unset and empty values")
		}
	}
	project, err := Load(context.Background(), Options{Filename: path, Environment: map[string]string{"MESSAGE": "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	service := project.Services["worker"]
	if service.Image != "busybox:1.37" || strings.Join(service.Command, "|") != "echo|hello|$HOME" {
		t.Fatalf("unexpected substitution: image=%s command=%q", service.Image, service.Command)
	}
}

func TestCapabilityGate(t *testing.T) {
	for _, field := range []string{
		"env_file: /does-not-exist.env", "label_file: /does-not-exist.labels", "profiles: [optional]",
		"build: .",
		"extends: {file: /does-not-exist.yaml, service: other}", "networks: [default]",
	} {
		t.Run(field, func(t *testing.T) {
			path := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37\n    "+field+"\n")
			_, err := Load(context.Background(), Options{Filename: path})
			if err == nil || !strings.Contains(err.Error(), "unsupported: services.worker.") {
				t.Fatalf("wanted capability error before file resolution, got %v", err)
			}
		})
	}
	for _, root := range []string{"include: /does-not-exist.yaml\n", "networks: {default: {}}\n", "volumes: {data: {driver: custom}}\n"} {
		_, err := Load(context.Background(), Options{Filename: writeCompose(t, root+"services:\n  worker:\n    image: busybox:1.37\n")})
		if err == nil || !strings.Contains(err.Error(), "unsupported:") {
			t.Fatalf("wanted top-level capability error, got %v", err)
		}
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, input := range []string{"", "[", "services: []", "services: {worker: {image: busybox, command: '\"unclosed'}}", "services: {worker: {image: busybox, command: [5]}}", "services: {}\n---\ninclude: /does-not-exist.yaml\n"} {
		if _, err := Load(context.Background(), Options{Filename: writeCompose(t, input)}); err == nil {
			t.Fatalf("expected error for %q", input)
		}
	}
}

func TestAnchors(t *testing.T) {
	path := writeCompose(t, "x-base: &base\n  image: busybox:1.37\nservices:\n  worker:\n    <<: *base\n    command: ['sleep', '10']\n")
	if _, err := Load(context.Background(), Options{Filename: path}); err != nil {
		t.Fatal(err)
	}
}

func TestUnsupportedNetworkFixture(t *testing.T) {
	_, err := Load(context.Background(), Options{Filename: "../../testdata/go/unsupported-network.yaml"})
	if err == nil || !strings.Contains(err.Error(), "unsupported: networks") {
		t.Fatalf("expected unsupported network diagnostic: %v", err)
	}
}

func TestNetworkGateStillRejectsAdditionalSemantics(t *testing.T) {
	for _, input := range []string{
		"networks: {proxy: {internal: true}}\nservices: {web: {image: nginx:stable, networks: [proxy]}}",
		"networks: {proxy: {driver: macvlan}}\nservices: {web: {image: nginx:stable, networks: [proxy]}}",
		"networks: {proxy: {}}\nservices: {web: {image: nginx:stable, networks: {proxy: {aliases: [alias]}}}}",
	} {
		_, err := Load(context.Background(), Options{Filename: writeCompose(t, input), AllowPodNetworking: true})
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("expected network option error, got %v", err)
		}
	}
}
