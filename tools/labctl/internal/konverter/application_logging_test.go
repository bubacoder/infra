package konverter

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func loggingFixture(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"broker.yaml":        "name: broker\nservices:\n  broker:\n    image: example.invalid/broker:1\n    restart: always\n    volumes:\n      - ./config:/etc/broker\n",
		"config/broker.conf": "persistence true\nlog_dest file /logs/broker.log\nlog_type warning\nlistener 1883\n",
		"logging.yaml":       "version: 1\nservices:\n  broker:\n    console:\n      adapter: mosquitto\n      target: /etc/broker/broker.conf\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "broker.yaml"), filepath.Join(dir, "logging.yaml"), filepath.Join(dir, "out.yaml")
}

func TestApplicationLoggingRefusesInvalidInputsWithoutReplacingOutput(t *testing.T) {
	cases := map[string]string{
		"unknown-field": "{unknown: true}",
		"wrong-files":   "{files: {}}",
		"old-console":   "{console: {adapter: mosquitto, target: /etc/broker/broker.conf}}",
		"empty-policy":  "{}",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			compose, _, output := loggingFixture(t)
			input := "name: broker\nservices:\n  broker:\n    image: example.invalid/broker:1\n    volumes: ['./config:/etc/broker']\n    x-kubernetes:\n      applicationLogging: " + content + "\n"
			if err := os.WriteFile(compose, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output, []byte("retained-output"), 0600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			code := run(context.Background(), []string{"--compose", compose, "--output", output}, &stderr)
			if code == 0 {
				t.Fatal("invalid logging input succeeded")
			}
			after, _ := os.ReadFile(output)
			if string(after) != "retained-output" {
				t.Fatal("failure overwrote previous output")
			}
		})
	}
}

func TestApplicationLoggingFileSourceMissingMountFailsClosed(t *testing.T) {
	compose, _, output := loggingFixture(t)
	content := "name: broker\nservices:\n  broker:\n    image: example.invalid/broker:1\n    x-kubernetes:\n      applicationLogging:\n        relayRunAsRoot: true\n        files:\n          - name: events\n            mount: /logs\n            dedicated: true\n            include: events.log\n"
	if err := os.WriteFile(compose, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("retained-output"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{
		"--compose", compose, "--output", output,
	}, &stderr); code == 0 {
		t.Fatal("missing source mount was silently accepted")
	}
	after, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != "retained-output" {
		t.Fatal("failure overwrote previous output")
	}
}

func TestApplicationLoggingFileRelay(t *testing.T) {
	compose, _, output := loggingFixture(t)
	base := "name: example\nservices:\n  broker:\n    image: example.invalid/broker:1\n    volumes:\n      - logs:/logs\n    x-kubernetes:\n      applicationLogging:\n"
	volumes := "volumes:\n  logs: {}\n"
	logging := "        relayRunAsRoot: true\n        files:\n          - name: events\n            mount: /logs\n            dedicated: true\n            include: events.log\n"
	if err := os.WriteFile(compose, []byte(base+logging+volumes), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--compose", compose, "--output", output}
	var stderr bytes.Buffer
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("conversion failed (%d): %s", code, stderr.String())
	}
	first, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"fluent/fluent-bit:5.2.1@sha256:", "Follow_Symlinks Off", "/relay-source-0/events.log", "readOnlyRootFilesystem: true"} {
		if !bytes.Contains(first, []byte(expected)) {
			t.Fatalf("output missing %q", expected)
		}
	}
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("repeat conversion failed (%d): %s", code, stderr.String())
	}
	second, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("file relay output is not deterministic")
	}
	if err := os.WriteFile(compose, []byte(base+"        relayDisabled: true\n"+volumes), 0600); err != nil {
		t.Fatal(err)
	}
	if code := run(context.Background(), args, &stderr); code != 0 {
		t.Fatalf("disabled conversion failed (%d): %s", code, stderr.String())
	}
	disabled, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	type resource struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
		Data map[string]string `yaml:"data"`
	}
	configMap := func(data []byte) resource {
		t.Helper()
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var object resource
			err := decoder.Decode(&object)
			if err == io.EOF {
				t.Fatal("relay ConfigMap not found")
			}
			if err != nil {
				t.Fatal(err)
			}
			if object.Kind == "ConfigMap" && strings.HasPrefix(object.Metadata.Name, "log-relay-") {
				return object
			}
		}
	}
	activeCM, disabledCM := configMap(first), configMap(disabled)
	if activeCM.Metadata.Name != disabledCM.Metadata.Name || len(activeCM.Data) == 0 || len(disabledCM.Data) != 0 {
		t.Fatal("disabled relay did not retain the same inert ConfigMap")
	}
	if bytes.Contains(disabled, []byte("fluent/fluent-bit:5.2.1@sha256:")) ||
		bytes.Contains(disabled, []byte("/relay-state")) {
		t.Fatal("disabled conversion retained the sidecar or state mount")
	}
}

func TestApplicationLoggingObsoleteConfigAndInputProtection(t *testing.T) {
	compose, policy, output := loggingFixture(t)
	config := filepath.Join(filepath.Dir(policy), "converter.yaml")
	if err := os.WriteFile(config, []byte("version: 1\napplicationLogging: logging.yaml\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("retained-output"), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--compose", compose, "--output", output, "--config", config}, &stderr); code == 0 {
		t.Fatal("obsolete external logging config accepted")
	}
	if after, err := os.ReadFile(output); err != nil || string(after) != "retained-output" {
		t.Fatal("obsolete config replaced existing output")
	}
	if code := run(context.Background(), []string{"--compose", compose, "--output", output, "--application-logging", policy}, &stderr); code == 0 {
		t.Fatal("obsolete external logging flag accepted")
	}
	for _, protected := range []string{filepath.Join(filepath.Dir(compose), "config/broker.conf")} {
		before, _ := os.ReadFile(protected)
		if code := run(context.Background(), []string{"--compose", compose, "--output", protected}, &stderr); code == 0 {
			t.Fatal("logging input overwritten")
		}
		after, _ := os.ReadFile(protected)
		if !bytes.Equal(before, after) {
			t.Fatal("protected input changed")
		}
	}
}
