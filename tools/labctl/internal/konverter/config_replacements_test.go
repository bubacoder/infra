package konverter

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func replacementFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	source := "testdata/go/config-replacements"
	err := filepath.WalkDir(source, func(filename string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, filename)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		data, err := os.ReadFile(filename)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func runReplacement(t *testing.T, dir, output string, extra ...string) (int, string) {
	t.Helper()
	args := []string{"--compose", filepath.Join(dir, "compose.yaml"), "--config", filepath.Join(dir, "common.yaml"), "--output", output}
	args = append(args, extra...)
	var log bytes.Buffer
	code := run(context.Background(), args, &log)
	return code, log.String()
}

func TestProfileConfigReplacements(t *testing.T) {
	dir := replacementFixture(t)
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatalf("%d: %s", code, log)
	}
	data, _ := os.ReadFile(output)
	if !strings.Contains(string(data), "mode: cluster") || strings.Contains(string(data), "DockerOnly") || !strings.Contains(string(data), "unchanged: true") {
		t.Fatal("replacement did not preserve selective snapshot behavior")
	}
	original, _ := os.ReadFile(filepath.Join(dir, "config/docker.yaml"))
	if string(original) != "DockerOnly: dockerproxy\n" {
		t.Fatal("Docker input edited")
	}
	first := bytes.Clone(data)
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatal(log)
	}
	second, _ := os.ReadFile(output)
	if !bytes.Equal(first, second) {
		t.Fatal("nondeterministic replacement output")
	}
	// Without the profile opt-in the same Compose source retains Docker config.
	var log bytes.Buffer
	if run(context.Background(), []string{"--compose", filepath.Join(dir, "compose.yaml"), "--output", output}, &log) != 0 {
		t.Fatal(&log)
	}
	data, _ = os.ReadFile(output)
	if !strings.Contains(string(data), "DockerOnly") {
		t.Fatal("replacement applied without opt-in")
	}
}

func TestReplacementFailuresPreserveOutput(t *testing.T) {
	for name, mutate := range map[string]func(string){
		"missing-target": func(p string) {
			rewrite(t, p, "kubernetes.yaml", "/app/config/docker.yaml", "/app/config/missing.yaml")
		},
		"unknown-service": func(p string) { rewrite(t, p, "kubernetes.yaml", "  dashboard:", "  absent:") },
		"duplicate-target": func(p string) {
			rewrite(t, p, "kubernetes.yaml", "/app/config/docker.yaml", "/app/config/kubernetes.yaml")
		},
		"escape": func(p string) { rewrite(t, p, "kubernetes.yaml", "kubernetes-config/docker.yaml", "../outside.yaml") },
		"missing-source": func(p string) {
			rewrite(t, p, "kubernetes.yaml", "kubernetes-config/docker.yaml", "kubernetes-config/missing.yaml")
		},
		"directory-source":  func(p string) { rewrite(t, p, "kubernetes.yaml", "kubernetes-config/docker.yaml", "kubernetes-config") },
		"non-config-target": func(p string) { rewrite(t, p, "compose.yaml", "./config:/app/config", "/srv/data:/app/config") },
		"empty-list": func(p string) {
			os.WriteFile(filepath.Join(p, "kubernetes.yaml"), []byte("version: 1\nconfigFiles:\n  dashboard: []\n"), 0600)
		},
		"oversize": func(p string) {
			os.WriteFile(filepath.Join(p, "kubernetes-config/docker.yaml"), bytes.Repeat([]byte("x"), 1024*1024+1), 0600)
		},
		"symlink-escape": func(p string) {
			os.Remove(filepath.Join(p, "kubernetes-config/docker.yaml"))
			os.Symlink(filepath.Join(t.TempDir(), "outside"), filepath.Join(p, "kubernetes-config/docker.yaml"))
		},
		"shared-alias": func(p string) { os.Symlink("docker.yaml", filepath.Join(p, "config/alias.yaml")) },
		"shared-hardlink": func(p string) {
			if err := os.Link(filepath.Join(p, "config/docker.yaml"), filepath.Join(p, "config/alias.yaml")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := replacementFixture(t)
			mutate(dir)
			output := filepath.Join(dir, "out.yaml")
			os.WriteFile(output, []byte("keep"), 0600)
			for _, flags := range [][]string{nil, {"--allow-unsupported"}} {
				if code, _ := runReplacement(t, dir, output, flags...); code == 0 {
					t.Fatal("invalid replacement accepted")
				}
				data, _ := os.ReadFile(output)
				if string(data) != "keep" {
					t.Fatal("failed conversion replaced output")
				}
			}
		})
	}
}

func rewrite(t *testing.T, directory, name, old, value string) {
	t.Helper()
	p := filepath.Join(directory, name)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(b), old, value)), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReplacementInputsCannotBeOutputs(t *testing.T) {
	for _, input := range []string{"kubernetes-config/docker.yaml", "config/docker.yaml"} {
		for _, alias := range []string{"direct", "hardlink", "symlink"} {
			t.Run(input+"/"+alias, func(t *testing.T) {
				dir := replacementFixture(t)
				source := filepath.Join(dir, input)
				output := source
				if alias != "direct" {
					output = filepath.Join(dir, "output-alias.yaml")
					var err error
					if alias == "hardlink" {
						err = os.Link(source, output)
					} else {
						err = os.Symlink(source, output)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				before, _ := os.ReadFile(source)
				if code, _ := runReplacement(t, dir, output); code == 0 {
					t.Fatal("input selected as output")
				}
				after, _ := os.ReadFile(source)
				if !bytes.Equal(before, after) {
					t.Fatal("input overwritten")
				}
			})
		}
	}
}

func TestReplacementProfilePathsAndAccess(t *testing.T) {
	dir := replacementFixture(t)
	if err := os.Mkdir(filepath.Join(dir, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kubernetes.yaml", "kubernetes-config"} {
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, "profiles", name)); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(t, dir, "common.yaml", "file: kubernetes.yaml", "file: profiles/kubernetes.yaml")
	access, err := os.ReadFile("testdata/go/access/kubernetes-access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles", "kubernetes-access.yaml"), access, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profiles", "kubernetes.yaml")
	data, _ := os.ReadFile(path)
	os.WriteFile(path, append(data, []byte("access: kubernetes-access.yaml\n")...), 0600)
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatal(log)
	}
	data, _ = os.ReadFile(output)
	if !strings.Contains(string(data), "kind: ServiceAccount") || !strings.Contains(string(data), "mode: cluster") {
		t.Fatal("profile features did not compose")
	}
}

func TestReplacementBinaryAndEmptyFiles(t *testing.T) {
	dir := replacementFixture(t)
	os.WriteFile(filepath.Join(dir, "kubernetes-config", "docker.yaml"), []byte{0xff, 0x00}, 0600)
	os.WriteFile(filepath.Join(dir, "kubernetes-config", "kubernetes.yaml"), nil, 0600)
	output := filepath.Join(dir, "out.yaml")
	if code, log := runReplacement(t, dir, output); code != 0 {
		t.Fatal(log)
	}
	data, _ := os.ReadFile(output)
	if !strings.Contains(string(data), "binaryData:") || !strings.Contains(string(data), "/wA=") {
		t.Fatal("binary replacement not encoded")
	}
	if strings.Contains(string(data), "mode: disabled") {
		t.Fatal("empty replacement not applied")
	}
}

func TestReplacementAggregateLimit(t *testing.T) {
	dir := replacementFixture(t)
	for _, name := range []string{"docker.yaml", "kubernetes.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, "kubernetes-config", name), bytes.Repeat([]byte("a"), 600*1024), 0600); err != nil {
			t.Fatal(err)
		}
	}
	output := filepath.Join(dir, "out.yaml")
	os.WriteFile(output, []byte("keep"), 0600)
	if code, log := runReplacement(t, dir, output); code == 0 || !strings.Contains(log, "exceeds 1MiB") {
		t.Fatalf("aggregate limit not enforced: %d %s", code, log)
	}
	data, _ := os.ReadFile(output)
	if string(data) != "keep" {
		t.Fatal("output changed on aggregate failure")
	}
}
