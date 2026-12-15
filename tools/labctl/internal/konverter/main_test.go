package konverter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "worker.yml")
	if err := os.WriteFile(input, []byte("services:\n  worker:\n    image: busybox:1.37\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", input, "-v"}, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	output := filepath.Join(dir, "worker-k8s.yml")
	content, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(content, []byte("kind: Deployment")) || !strings.Contains(stderr.String(), "Wrote 2 resources") {
		t.Fatalf("unexpected output: %s %v %s", content, err, &stderr)
	}
	// Conversion failures must preserve an existing manifest byte-for-byte.
	if err := os.WriteFile(input, []byte("services:\n  worker:\n    image: busybox:1.37\n    restart: 'no'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run(context.Background(), []string{"--compose", input}, &stderr); code != 1 {
		t.Fatalf("wanted conversion error: %d %s", code, &stderr)
	}
	after, _ := os.ReadFile(output)
	if !bytes.Equal(content, after) {
		t.Fatal("failed conversion changed existing output")
	}
}

func TestCLIExitCodes(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.yaml")
	if err := os.WriteFile(input, []byte("services: {worker: {image: busybox:1.37}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args []string
		code int
	}{
		{[]string{"--help"}, 0}, {nil, 2}, {[]string{"--unknown"}, 2},
		{[]string{"--compose", filepath.Join(dir, "absent.yaml")}, 2},
		{[]string{"--compose", dir}, 2},
		{[]string{"--compose", input, "--output", input}, 1},
		{[]string{"--compose", input, "--cluster-env-path", filepath.Join(dir, "absent")}, 2},
		{[]string{"--compose", input, "--output", filepath.Join(dir, "missing", "output.yaml")}, 2},
		{[]string{"--compose", input, "--env", "invalid"}, 2},
		{[]string{"--compose", input, "--compose", input}, 2},
	}
	for _, tc := range cases {
		var stderr bytes.Buffer
		if code := run(context.Background(), tc.args, &stderr); code != tc.code {
			t.Fatalf("%q: wanted %d, got %d: %s", tc.args, tc.code, code, &stderr)
		}
	}
}

func TestCLIValidationOrder(t *testing.T) {
	input := filepath.Join(t.TempDir(), "absent.yaml")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "compose before policies",
			args: []string{"--network-policy=invalid"},
			want: "Error: --compose FILE is required; positional arguments are not supported\n",
		},
		{
			name: "positionals before policies",
			args: []string{"--compose", input, "--network-policy=invalid", "extra"},
			want: "Error: --compose FILE is required; positional arguments are not supported\n",
		},
		{
			name: "network before publication",
			args: []string{"--compose", input, "--network-policy=invalid", "--publish-mode=invalid"},
			want: "Error: --network-policy must be cilium, reject or none\n",
		},
		{
			name: "publication before devices",
			args: []string{"--compose", input, "--publish-mode=invalid", "--device-policy=invalid"},
			want: "Error: --publish-mode must be nodeport or loadbalancer\n",
		},
		{
			name: "devices before dependencies",
			args: []string{"--compose", input, "--device-policy=invalid", "--dependency-policy=invalid"},
			want: "Error: --device-policy must be reject, disabled or enabled\n",
		},
		{
			name: "dependencies before input stat",
			args: []string{"--compose", input, "--dependency-policy=invalid"},
			want: "Error: dependency policy must be reject/app-retry; logging policy must be reject/cluster\n",
		},
		{
			name: "logging before input stat",
			args: []string{"--compose", input, "--logging-policy=invalid"},
			want: "Error: dependency policy must be reject/app-retry; logging policy must be reject/cluster\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			code := run(context.Background(), tc.args, &stderr)
			if code != 2 || stderr.String() != tc.want {
				t.Fatalf("got exit %d, stderr %q; want exit 2, stderr %q", code, stderr.String(), tc.want)
			}
		})
	}
}

func TestCLIExplicitEnvironment(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.yaml")
	output := filepath.Join(dir, "output.yaml")
	if err := os.WriteFile(input, []byte("services: {worker: {image: 'busybox:${TAG:?provide TAG}'}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	args := []string{"--compose", input, "-o", output, "--env", "TAG=old", "--env", "TAG=1.37"}
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	content, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(content, []byte("image: busybox:1.37")) {
		t.Fatalf("unexpected explicit environment output: %s %v", content, err)
	}
}

func TestCLICurrentUsageGuidance(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.yaml")
	output := filepath.Join(dir, "output.yaml")
	for _, tc := range []struct {
		name    string
		content string
		args    []string
		code    int
		want    string
	}{
		{"help", "", []string{"--help"}, 0, "selected unsupported fields"},
		{"unsupported", "services: {worker: {image: busybox:1.37, network_mode: bridge}}\n", nil, 1, "not supported by Konverter"},
		{"host-acknowledgement", "services: {worker: {image: busybox:1.37, network_mode: host}}\n", nil, 1, "konverter.host-network"},
		{"network", "services: {worker: {image: busybox:1.37, networks: [proxy]}}\nnetworks: {proxy: {}}\n", []string{"--network-policy=reject"}, 1, "--network-policy=cilium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(input, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"--compose", input, "--output", output}, tc.args...)
			var stderr bytes.Buffer
			if code := run(context.Background(), args, &stderr); code != tc.code {
				t.Fatalf("wanted %d, got %d: %s", tc.code, code, &stderr)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("missing current usage guidance %q: %s", tc.want, &stderr)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatal("help or failed conversion must not create output")
			}
		})
	}
}

func TestCLIRejectsLossyCommandOverrides(t *testing.T) {
	for _, fields := range []string{"command: []", "command: ''", "entrypoint: []", "entrypoint: ''", "entrypoint: /bin/sh"} {
		t.Run(fields, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "input.yaml")
			output := filepath.Join(dir, "output.yaml")
			content := "services:\n  worker:\n    image: busybox:1.37\n    " + fields + "\n"
			if err := os.WriteFile(input, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			if code := run(context.Background(), []string{"--compose", input, "--output", output}, &stderr); code != 1 {
				t.Fatalf("wanted semantic error, got %d: %s", code, &stderr)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatal("failed conversion must not create output")
			}
		})
	}
}

func TestCLITraefikProxyRequiresOptInAndDomain(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output.yaml")
	if err := os.WriteFile(output, []byte("previous manifest"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"--compose", "testdata/go/traefik-proxy.yaml", "--output", output}
	for _, extra := range [][]string{nil, {"--network-policy=none"}, {"--network-policy=invalid"}} {
		var stderr bytes.Buffer
		args := append(append([]string(nil), base...), extra...)
		if code := run(context.Background(), args, &stderr); code == 0 {
			t.Fatal("missing explicit network choice/domain or invalid mode should fail")
		}
		content, _ := os.ReadFile(output)
		if string(content) != "previous manifest" {
			t.Fatal("routing error changed existing manifest")
		}
	}
	var stderr bytes.Buffer
	args := append(base, "--network-policy=none", "--env", "MYDOMAIN=example.invalid")
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	content, err := os.ReadFile(output)
	if err != nil || bytes.Count(content, []byte("---\n")) != 3 || !bytes.Contains(content, []byte("kind: IngressRoute")) || !bytes.Contains(content, []byte("kind: Service")) || bytes.Contains(content, []byte("CiliumNetworkPolicy")) {
		t.Fatalf("unexpected resources: %s %v", content, err)
	}
	if !strings.Contains(stderr.String(), "no Docker network attachments, isolation") || !strings.Contains(stderr.String(), "middleware must already exist") {
		t.Fatalf("missing safety/dependency diagnostics: %s", &stderr)
	}
}

func TestCLIOmissionWarningWithholdsInputValues(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output.yaml")
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", "testdata/go/extra-hosts.yaml", "--output", output}, &stderr); code != 0 {
		t.Fatalf("conversion failed (%d): %s", code, &stderr)
	}
	diagnostics := stderr.String()
	if strings.Count(diagnostics, "services.frontend.extra_hosts") != 1 ||
		strings.Contains(diagnostics, "synthetic-host.example.invalid") || strings.Contains(diagnostics, "192.0.2.10") {
		t.Fatal("expected one omission warning without input values")
	}
}

func TestCLILoadingFailuresPreserveOutput(t *testing.T) {
	for _, scenario := range []string{"missing-config", "large-config", "bad-dotenv", "quoted-privilege", "invalid-stop-grace-period"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "compose.yaml")
			output := filepath.Join(dir, "output.yaml")
			cluster := filepath.Join(dir, "cluster")
			if err := os.MkdirAll(filepath.Join(dir, "config"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(cluster, 0o700); err != nil {
				t.Fatal(err)
			}
			fields := "volumes: ['./config/app:/app:ro']"
			want := 1
			switch scenario {
			case "missing-config":
				want = 2
			case "large-config":
				if err := os.WriteFile(filepath.Join(dir, "config", "app"), bytes.Repeat([]byte("x"), 1024*1024+1), 0o600); err != nil {
					t.Fatal(err)
				}
			case "bad-dotenv":
				fields = "command: ['sleep', '1']"
				if err := os.WriteFile(filepath.Join(cluster, ".env"), []byte("INVALID LINE sensitive-marker\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "quoted-privilege":
				fields = "privileged: 'false'"
			case "invalid-stop-grace-period":
				fields = "stop_grace_period: invalid"
			}
			if err := os.WriteFile(input, []byte("services:\n  worker:\n    image: busybox:1.37\n    "+fields+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output, []byte("previous"), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			code := run(context.Background(), []string{"--compose", input, "--output", output, "--cluster-env-path", cluster, "--allow-unsupported"}, &stderr)
			if code != want || strings.Contains(stderr.String(), "sensitive-marker") {
				t.Fatalf("wrong exit classification or secret exposure: %d %s", code, &stderr)
			}
			content, _ := os.ReadFile(output)
			if string(content) != "previous" {
				t.Fatal("failed load destroyed previous manifest")
			}
			temporary, _ := filepath.Glob(filepath.Join(dir, ".konverter-*.tmp"))
			if len(temporary) != 0 {
				t.Fatal("failed load leaked temporary files")
			}
		})
	}
}
