package labctl

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type recordedDocker struct {
	invocations  []Invocation
	inspectError bool
	runError     error
	configOutput string
}

func (d *recordedDocker) Run(_ context.Context, invocation Invocation) error {
	d.invocations = append(d.invocations, invocation)
	if d.configOutput != "" && len(invocation.Args) > 0 &&
		strings.Contains(strings.Join(invocation.Args, " "), "config --format json") {
		_, _ = io.WriteString(invocation.Stdout, d.configOutput)
	}
	if d.inspectError && len(invocation.Args) >= 2 &&
		invocation.Args[0] == "network" && invocation.Args[1] == "inspect" {
		return os.ErrNotExist
	}
	if d.runError != nil {
		return d.runError
	}
	return nil
}

func TestServiceUpUsesManifestAndIgnoresDotenv(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "docker", "ai", "ollama", "ollama.yaml"), `
services:
  ollama:
    image: example.invalid/ollama
`)
	writeFile(t, filepath.Join(root, "docker", "ai", "ollama", "ollama-amdgpu.yaml"), `
services:
  ollama:
    devices: ["/dev/dri"]
`)
	hostConfig := filepath.Join(root, "config", "profiles", "host")
	writeFile(t, filepath.Join(root, "config", "docker", ".env"), "COMMON=1\n")
	writeFile(t, filepath.Join(hostConfig, ".env"), "GPU_COMPOSE_SUFFIX=amdgpu\n")
	writeFile(t, filepath.Join(root, "config", "docker", ".env.ollama"), "SERVICE=1\n")
	writeFile(t, filepath.Join(hostConfig, ".env.ollama"), "HOST_SERVICE=1\n")
	writeFile(t, filepath.Join(hostConfig, "services.yaml"), "defaults:\n  environment: {GPU_COMPOSE_SUFFIX: amdgpu}\nservices:\n  - ai/ollama: {}\n")

	docker := &recordedDocker{configOutput: `{}`}
	controller := New(root, "host", docker, io.Discard, io.Discard)
	if err := controller.Service(context.Background(), "up", "ai/ollama", DockerOptions{}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"compose",
		"-f", filepath.Join(root, "docker", "ai", "ollama", "ollama.yaml"),
		"-f", filepath.Join(root, "docker", "ai", "ollama", "ollama-amdgpu.yaml"),
		"--env-file", os.DevNull,
		"up", "--detach",
	}
	if len(docker.invocations) != 2 {
		t.Fatalf("invocations = %d, want 2", len(docker.invocations))
	}
	if !reflect.DeepEqual(docker.invocations[1].Args, want) {
		t.Errorf("arguments = %#v, want %#v", docker.invocations[1].Args, want)
	}
	if _, ok := docker.invocations[1].Env["COMMON"]; ok {
		t.Fatal("legacy dotenv value was included in the child environment")
	}
}

func TestGPUOverrideAddsBuildAndExternalNetwork(t *testing.T) {
	root := t.TempDir()
	stackDir := filepath.Join(root, "docker", "ai", "app")
	base := filepath.Join(stackDir, "app.yaml")
	override := filepath.Join(stackDir, "app-gpu.yaml")
	hostEnv := filepath.Join(root, "config", "profiles", "host", ".env")
	writeFile(t, base, "services:\n  app:\n    image: example.invalid/app\n")
	writeFile(t, override, "services:\n  app:\n    build: .\nnetworks:\n  gpu:\n    external: true\n    name: ${GPU_NETWORK}\n")
	writeFile(t, hostEnv, "GPU_COMPOSE_SUFFIX=gpu\nGPU_NETWORK=gpu-shared\n")
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "defaults:\n  environment: {GPU_COMPOSE_SUFFIX: gpu, GPU_NETWORK: gpu-shared}\nservices:\n  - ai/app: {}\n")
	docker := &recordedDocker{
		inspectError: true,
		configOutput: `{"services":{"app":{"image":"example.invalid/app","build":{"context":"."}}},"networks":{"gpu":{"external":true,"name":"gpu-shared"}}}`,
	}
	controller := New(root, "host", docker, io.Discard, io.Discard)

	if err := controller.Service(context.Background(), "up", "ai/app", DockerOptions{PullBeforeStart: true}); err != nil {
		t.Fatal(err)
	}
	baseArgs := []string{"compose", "-f", base, "-f", override, "--env-file", os.DevNull}
	configArgs := append(append([]string{}, baseArgs...), "config", "--format", "json", "--no-env-resolution")
	want := [][]string{
		configArgs,
		{"network", "inspect", "gpu-shared"},
		{"network", "create", "--driver", "bridge", "gpu-shared"},
		configArgs,
		append(append([]string{}, baseArgs...), "build", "--pull"),
		append(append([]string{}, baseArgs...), "pull", "--ignore-buildable"),
		append(append([]string{}, baseArgs...), "up", "--detach"),
	}
	var got [][]string
	for _, invocation := range docker.invocations {
		got = append(got, invocation.Args)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("invocations = %#v, want %#v", got, want)
	}
}

func TestServiceCreatesMissingExternalNetworksBeforeStart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	writeFile(t, filepath.Join(root, "docker", "core", "app", "app.yaml"), `
services:
  app:
    image: example.invalid/app
networks:
  named:
    external:
      name: shared-network
  fallback:
    external: true
`)
	docker := &recordedDocker{inspectError: true}
	controller := New(root, "host", docker, io.Discard, io.Discard)
	if err := controller.Service(context.Background(), "up", "core/app", DockerOptions{}); err != nil {
		t.Fatal(err)
	}

	var got [][]string
	for _, invocation := range docker.invocations {
		got = append(got, invocation.Args)
	}
	want := [][]string{
		{"network", "inspect", "fallback"},
		{"network", "create", "--driver", "bridge", "fallback"},
		{"network", "inspect", "shared-network"},
		{"network", "create", "--driver", "bridge", "shared-network"},
		{
			"compose", "-f", filepath.Join(root, "docker", "core", "app", "app.yaml"),
			"--env-file", os.DevNull,
			"up", "--detach",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("invocations = %#v, want %#v", got, want)
	}
}

func TestApplyConfigDefaultsStateAndRespectsOrder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hostConfig := filepath.Join(root, "config", "profiles", "host")
	writeFile(t, filepath.Join(root, "docker", "first", "one", "one.yaml"), "services: {}\n")
	writeFile(t, filepath.Join(root, "docker", "second", "two", "two.yaml"), "services: {}\n")
	writeFile(t, filepath.Join(hostConfig, "services.yaml"), `
services:
  - first/one: {}
  - second/two:
      state: restart
      note: Preserved operator metadata
`)
	docker := &recordedDocker{}
	controller := New(root, "host", docker, io.Discard, io.Discard)
	if err := controller.ApplyConfig(context.Background(), "", "", DockerOptions{}); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, invocation := range docker.invocations {
		got = append(got, strings.Join(invocation.Args, " "))
	}
	want := []string{
		"compose -f " + filepath.Join(root, "docker", "first", "one", "one.yaml") +
			" --env-file " + os.DevNull + " up --detach",
		"compose -f " + filepath.Join(root, "docker", "second", "two", "two.yaml") +
			" --env-file " + os.DevNull + " restart",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("operations = %#v, want %#v", got, want)
	}
}

func TestServiceRejectsPathTraversal(t *testing.T) {
	t.Parallel()
	controller := New(t.TempDir(), "host", &recordedDocker{}, io.Discard, io.Discard)
	err := controller.Service(context.Background(), "up", "core/../app", DockerOptions{})
	if err == nil || !strings.Contains(err.Error(), "invalid path component") {
		t.Fatalf("error = %v, want path validation error", err)
	}
}

func TestServiceOperationsForwardComposeArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		operation string
		options   DockerOptions
		want      []string
	}{
		{"down", "down", DockerOptions{}, []string{"down"}},
		{"restart", "restart", DockerOptions{}, []string{"restart"}},
		{"recreate", "recreate", DockerOptions{}, []string{"up", "--detach", "--force-recreate"}},
		{"config", "config", DockerOptions{}, []string{"config", "--no-interpolate", "--no-env-resolution"}},
		{
			"logs",
			"logs",
			DockerOptions{Follow: true, Tail: "50", Since: "10m", Timestamps: true},
			[]string{"logs", "--follow", "--tail", "50", "--since", "10m", "--timestamps"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
			composeFile := filepath.Join(root, "docker", "core", "app", "app.yaml")
			writeFile(t, composeFile, "services: {}\n")
			docker := &recordedDocker{}
			controller := New(root, "host", docker, io.Discard, io.Discard)

			if err := controller.Service(context.Background(), test.operation, "core/app",
				test.options); err != nil {
				t.Fatal(err)
			}
			if len(docker.invocations) != 1 {
				t.Fatalf("invocations = %d, want 1", len(docker.invocations))
			}
			want := append([]string{"compose", "-f", composeFile, "--env-file", os.DevNull}, test.want...)
			if !reflect.DeepEqual(docker.invocations[0].Args, want) {
				t.Errorf("arguments = %#v, want %#v", docker.invocations[0].Args, want)
			}
		})
	}
}

func TestPullBuildUsesBakeAndQuiet(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	composeFile := filepath.Join(root, "docker", "dev", "app", "app.yaml")
	writeFile(t, composeFile, "services:\n  app:\n    build: .\n")
	docker := &recordedDocker{}
	controller := New(root, "host", docker, io.Discard, io.Discard)

	if err := controller.Service(context.Background(), "pull", "dev/app",
		DockerOptions{Quiet: true}); err != nil {
		t.Fatal(err)
	}
	if len(docker.invocations) != 2 {
		t.Fatalf("invocations = %d, want 2", len(docker.invocations))
	}
	invocation := docker.invocations[0]
	want := []string{"compose", "-f", composeFile, "--env-file", os.DevNull, "build", "--pull", "--quiet"}
	if !reflect.DeepEqual(invocation.Args, want) {
		t.Errorf("arguments = %#v, want %#v", invocation.Args, want)
	}
	if !reflect.DeepEqual(invocation.Env, map[string]string{"COMPOSE_BAKE": "true"}) {
		t.Errorf("environment = %#v", invocation.Env)
	}
	wantPull := []string{"compose", "-f", composeFile, "--env-file", os.DevNull, "pull", "--ignore-buildable", "--quiet"}
	if !reflect.DeepEqual(docker.invocations[1].Args, wantPull) {
		t.Errorf("pull arguments = %#v, want %#v", docker.invocations[1].Args, wantPull)
	}
}

func TestMissingServiceReturnsError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	controller := New(root, "host", &recordedDocker{}, io.Discard, io.Discard)
	if err := controller.Service(context.Background(), "up", "core/missing", DockerOptions{}); err == nil {
		t.Fatal("expected missing Compose file error")
	}
}

func TestInterpolatedExternalNetworkUsesResolvedCompose(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	writeFile(t, filepath.Join(root, "docker", "core", "app", "app.yaml"), "networks:\n  shared:\n    external: true\n    name: ${NETWORK_ID}\n")
	docker := &recordedDocker{configOutput: `{"networks":{"shared":{"external":true,"name":"resolved"}}}`}
	controller := New(root, "host", docker, io.Discard, io.Discard)
	if err := controller.Service(context.Background(), "up", "core/app", DockerOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(docker.invocations) != 3 || !reflect.DeepEqual(docker.invocations[1].Args, []string{"network", "inspect", "resolved"}) {
		t.Fatalf("unexpected invocations: %#v", docker.invocations)
	}
}

func TestApplyConfigRejectsTraversalBeforeSideEffects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hostConfig := filepath.Join(root, "config", "profiles", "host")
	writeFile(t, filepath.Join(hostConfig, "services.yaml"), `
services:
  - ../outside/app: {}
`)
	var stderr bytes.Buffer
	docker := &recordedDocker{}
	controller := New(root, "host", docker, io.Discard, &stderr)

	if err := controller.ApplyConfig(context.Background(), "", "", DockerOptions{}); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if len(docker.invocations) != 0 {
		t.Fatalf("invocations = %#v, want none", docker.invocations)
	}
	if _, err := os.Lstat(filepath.Join(root, "config", "profiles", "localhost")); !os.IsNotExist(err) {
		t.Fatal("invalid configuration changed localhost link")
	}
}

func TestMalformedNetworkWarningUsesControllerErrorWriter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	composeFile := filepath.Join(root, "docker", "core", "app", "app.yaml")
	writeFile(t, composeFile, "networks: [\n")
	var stderr bytes.Buffer
	docker := &recordedDocker{}
	controller := New(root, "host", docker, io.Discard, &stderr)

	if err := controller.Service(context.Background(), "up", "core/app", DockerOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "Warning: extract networks") {
		t.Errorf("stderr = %q, want network warning", stderr.String())
	}
	if len(docker.invocations) != 1 {
		t.Fatalf("invocations = %d, want Compose start", len(docker.invocations))
	}
}

func TestDockerFailureStopsOperation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config", "profiles", "host", "services.yaml"), "services: []\n")
	writeFile(t, filepath.Join(root, "docker", "core", "app", "app.yaml"), "services: {}\n")
	controller := New(root, "host", &recordedDocker{runError: errors.New("unavailable")},
		io.Discard, io.Discard)

	if err := controller.Service(context.Background(), "down", "core/app", DockerOptions{}); err == nil {
		t.Fatal("expected Docker error")
	}
}

func TestServiceRequiresManifestForEveryOperation(t *testing.T) {
	t.Parallel()
	for _, operation := range Operations {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "docker", "core", "app", "app.yaml"), "services: {}\n")
			writeFile(t, filepath.Join(root, "config", "profiles", "profile", ".env"), "LEGACY=value\n")
			docker := &recordedDocker{}
			controller := New(root, "profile", docker, io.Discard, io.Discard)

			err := controller.Service(context.Background(), operation, "core/app", DockerOptions{})
			want := filepath.Join(root, "config", "profiles", "profile", "services.yaml")
			if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want missing manifest at %s", err, want)
			}
			if !strings.Contains(err.Error(), "config-example/profiles/docker-host/services.yaml") {
				t.Fatalf("error = %v, want manifest creation guidance", err)
			}
			if len(docker.invocations) != 0 {
				t.Fatalf("invocations = %#v, want none", docker.invocations)
			}
		})
	}
}

func writeFile(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
