package labctl

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerOutputRedactsAcrossWrites(t *testing.T) {
	var output bytes.Buffer
	filter := newDockerRedactor(&output, []string{"abcde", "bc"})
	for _, fragment := range []string{"pre a", "b", "cd", "e and ", "bc", " post"} {
		if _, err := filter.Write([]byte(fragment)); err != nil {
			t.Fatal(err)
		}
	}
	if err := filter.drain(true); err != nil {
		t.Fatal(err)
	}
	if output.String() != "pre [REDACTED] and [REDACTED] post" {
		t.Fatal("secret was not redacted across output fragments")
	}
}

func TestDockerRedactionIsIndependentOfWriteBoundary(t *testing.T) {
	for _, tt := range []struct {
		name    string
		secrets []string
		input   string
		want    string
	}{
		{"no secrets", nil, "plain output", "plain output"},
		{"empty secret", []string{""}, "plain output", "plain output"},
		{"longest match", []string{"abc", "abcde"}, "abcde abc", "[REDACTED] [REDACTED]"},
		{"partial suffix", []string{"abcde"}, "abcde abcd", "[REDACTED] abcd"},
		{"overlapping candidates", []string{"aab", "abc"}, "aaabc aab", "a[REDACTED]c [REDACTED]"},
		{"prefix mismatch", []string{"abc", "abcde"}, "abcdx", "[REDACTED]dx"},
		{"prefix at final drain", []string{"abc", "abcde"}, "abcd", "[REDACTED]d"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for split := 0; split <= len(tt.input); split++ {
				var output bytes.Buffer
				filter := newDockerRedactor(&output, tt.secrets)
				for _, fragment := range []string{tt.input[:split], tt.input[split:]} {
					if _, err := filter.Write([]byte(fragment)); err != nil {
						t.Fatal(err)
					}
				}
				if err := filter.drain(true); err != nil {
					t.Fatal(err)
				}
				if got := output.String(); got != tt.want {
					t.Fatalf("split %d: got %q, want %q", split, got, tt.want)
				}
			}
		})
	}
}

func TestDockerRedactorStreamsUnrelatedOutput(t *testing.T) {
	var output bytes.Buffer
	filter := newDockerRedactor(&output, []string{"very-long-secret", "abc", "abcde"})
	for _, step := range []struct {
		input string
		want  string
	}{
		{"hello ", "hello "},
		{"ab", "hello "},
		{"x!", "hello abx!"},
		{"abc", "hello abx!"},
		{"de?", "hello abx![REDACTED]?"},
	} {
		if _, err := filter.Write([]byte(step.input)); err != nil {
			t.Fatal(err)
		}
		if got := output.String(); got != step.want {
			t.Fatalf("after %q: got %q, want %q", step.input, got, step.want)
		}
	}
	if err := filter.drain(true); err != nil {
		t.Fatal(err)
	}
}

func TestSecretInResolvedNetworkNeverBecomesArgument(t *testing.T) {
	root := t.TempDir()
	compose := filepath.Join(root, "app.yaml")
	writeFile(t, compose, "services: {}\nnetworks:\n  proxy:\n    external: true\n    name: ${NETWORK_NAME}\n")
	docker := &recordedDocker{configOutput: `{"networks":{"proxy":{"external":true,"name":"synthetic-secret"}}}`}
	c := &Controller{Docker: docker, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	err := c.createServiceNetworks(context.Background(), []string{compose}, []string{"compose", "-f", compose},
		map[string]string{"NETWORK_NAME": "synthetic-secret"}, []string{"synthetic-secret"})
	if err == nil || len(docker.invocations) != 1 {
		t.Fatal("secret network name was not rejected before network commands")
	}
	for _, call := range docker.invocations {
		if strings.Contains(strings.Join(call.Args, " "), "synthetic-secret") {
			t.Fatal("secret was passed as a command argument")
		}
	}
}

type leakingDocker struct{}

func (leakingDocker) Run(_ context.Context, invocation Invocation) error {
	_, _ = invocation.Stdout.Write([]byte("out: syn"))
	_, _ = invocation.Stdout.Write([]byte("thetic-value"))
	_, _ = invocation.Stderr.Write([]byte("err: synthetic-value"))
	return errors.New("synthetic-value")
}

func TestDockerCommandFiltersOutputAndError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := &Controller{Docker: leakingDocker{}, Out: &stdout, Err: &stderr}
	err := c.docker(context.Background(), []string{"compose", "up"}, nil, false, []string{"synthetic-value"})
	if err == nil || strings.Contains(stdout.String()+stderr.String()+err.Error(), "synthetic-value") {
		t.Fatal("secret leaked through output or error")
	}
	if !strings.Contains(stdout.String(), "[REDACTED]") || !strings.Contains(stderr.String(), "[REDACTED]") {
		t.Fatal("expected redacted output")
	}
}
