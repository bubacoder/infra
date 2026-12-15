package compose

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentOverlayLayers(t *testing.T) {
	root := t.TempDir()
	base, overlay := filepath.Join(root, "normal", "host"), filepath.Join(root, "target", "cluster")
	for i, filename := range []string{filepath.Join(root, "normal", ".env"), filepath.Join(base, ".env"), filepath.Join(root, "normal", ".env.worker"), filepath.Join(base, ".env.worker"), filepath.Join(overlay, ".env"), filepath.Join(overlay, ".env.worker")} {
		put(t, filename, "VALUE=layer"+string(rune('1'+i))+"\nONLY"+string(rune('1'+i))+"=present\n")
	}
	put(t, filepath.Join(root, "target", ".env"), "VALUE=unselected-parent\nLEAK=bad\n")
	put(t, filepath.Join(overlay, ".env.unrelated"), "INVALID PRIVATE FILE MUST NOT BE READ\n")
	snapshot, err := snapshotEnvironment(base, overlay, []string{"worker", "control"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := snapshot.load("worker", nil)
	if err != nil || worker["VALUE"] != "layer6" || worker["LEAK"] != "" {
		t.Fatalf("incorrect overlay precedence: %v %v", worker, err)
	}
	for _, key := range []string{"ONLY1", "ONLY2", "ONLY3", "ONLY4", "ONLY5", "ONLY6"} {
		if worker[key] != "present" {
			t.Fatal("sparse overlay discarded normal bindings")
		}
	}
	control, err := snapshot.load("control", nil)
	if err != nil || control["VALUE"] != "layer5" || control["ONLY4"] != "" || control["ONLY6"] != "" {
		t.Fatal("service environment leaked")
	}
	rootEnv, err := snapshot.load("", nil)
	if err != nil || rootEnv["VALUE"] != "layer5" || rootEnv["ONLY3"] != "" || rootEnv["ONLY6"] != "" {
		t.Fatal("service overlay affected root")
	}
	cli, err := snapshot.load("worker", map[string]string{"VALUE": "explicit"})
	if err != nil || cli["VALUE"] != "explicit" {
		t.Fatal("CLI must win")
	}
	put(t, filepath.Join(overlay, ".env.worker"), "ONLY6=present\n")
	snapshot, err = snapshotEnvironment(base, overlay, []string{"worker"})
	if err != nil {
		t.Fatal(err)
	}
	worker, err = snapshot.load("worker", nil)
	if err != nil || worker["VALUE"] != "layer5" {
		t.Fatal("normal service value overrode target generic value")
	}
}

func TestEnvironmentOverlayFixture(t *testing.T) {
	root := t.TempDir()
	fixture := "../../testdata/go/environment-overlays"
	for source, target := range map[string]string{"normal.env": "normal/.env", "kubernetes.env.worker": "target/.env.worker", "compose.yaml": "compose.yaml"} {
		data, err := os.ReadFile(filepath.Join(fixture, source))
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(root, target), string(data))
	}
	filename := filepath.Join(root, "compose.yaml")
	put(t, filepath.Join(root, "target", ".env.synthetic-different-name"), "UNSELECTED MALFORMED FILE\n")
	base := filepath.Join(root, "normal", "host")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_BACKEND_URL", "ambient-must-not-leak")
	for _, overlay := range []string{"", filepath.Join(root, "target")} {
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: base, EnvOverlayPath: overlay})
		if err != nil {
			t.Fatal(err)
		}
		worker := bundle.Project.Services["worker"].Environment
		want := "http://backend:8080"
		if overlay != "" {
			want = "http://backend.backend.svc:8080"
		}
		if *worker["BACKEND_URL"] != want || *worker["LOG_LEVEL"] != "info" || *worker["LITERAL"] != "unchanged" || worker["UNREFERENCED"] != nil || bundle.Project.Name != "synthetic-overlay" {
			t.Fatal("interpolation or sparse overlay incorrect")
		}
		if *bundle.Project.Services["control"].Environment["BACKEND_URL"] != "http://backend:8080" {
			t.Fatal("worker overlay leaked into control")
		}
		if overlay != "" && (*worker["EMPTY"] != "" || *worker["FALLBACK"] != "fallback") {
			t.Fatal("empty value semantics lost")
		}
	}
}

func TestEnvironmentOverlayExpansionAndSnapshots(t *testing.T) {
	root := t.TempDir()
	base, overlay := filepath.Join(root, "normal"), filepath.Join(root, "target")
	put(t, filepath.Join(base, ".env"), "HOST=normal\nURL=http://${HOST}\n")
	put(t, filepath.Join(base, ".env.worker"), "SERVICE=worker\n")
	put(t, filepath.Join(overlay, ".env"), "HOST=target\nCOPY=${HOST}\nFROM_SERVICE=${SERVICE:-generic}\nDOLLAR='literal $HOST'\n")
	put(t, filepath.Join(overlay, ".env.worker"), "FINAL=${COPY}\n")
	snapshot, err := snapshotEnvironment(base, overlay, []string{"worker", "control"})
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(base, ".env"), "HOST=changed\n")
	put(t, filepath.Join(overlay, ".env"), "BROKEN FILE\n")
	put(t, filepath.Join(overlay, ".env.control"), "SHOULD_NOT_APPEAR=late-created-file\n")
	for _, explicit := range []map[string]string{nil, {"HOST": "cli"}} {
		worker, err := snapshot.load("worker", explicit)
		if err != nil {
			t.Fatal(err)
		}
		url, copy := "http://normal", "target"
		if explicit != nil {
			url, copy = "http://cli", "cli"
		}
		if worker["URL"] != url || worker["COPY"] != copy || worker["FINAL"] != copy || worker["FROM_SERVICE"] != "worker" || worker["DOLLAR"] != "literal $HOST" {
			t.Fatalf("incorrect expansion or snapshots: %v", worker)
		}
	}
	rootEnv, err := snapshot.load("", nil)
	if err != nil || rootEnv["FROM_SERVICE"] != "generic" {
		t.Fatal("shared snapshot parsed in wrong context")
	}
	control, err := snapshot.load("control", nil)
	if err != nil || control["SHOULD_NOT_APPEAR"] != "" {
		t.Fatal("missing source file was not snapshotted")
	}
}

func TestEnvironmentOverlayWithoutBase(t *testing.T) {
	root := t.TempDir()
	overlay := filepath.Join(root, "target")
	put(t, filepath.Join(root, ".env"), "MODE=unselected\n")
	put(t, filepath.Join(overlay, ".env"), "PROJECT_NAME=target-project\nONLY=generic\n")
	put(t, filepath.Join(overlay, ".env.worker"), "ONLY=service\nPROJECT_NAME=service-project\n")
	filename := filepath.Join(root, "compose.yaml")
	put(t, filename, "name: ${PROJECT_NAME}\nservices:\n  worker:\n    image: example.invalid/synthetic:1\n    environment: [ONLY, 'MODE=${MODE:-default}']\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, EnvOverlayPath: overlay})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Project.Name != "target-project" || *bundle.Project.Services["worker"].Environment["ONLY"] != "service" || *bundle.Project.Services["worker"].Environment["MODE"] != "default" {
		t.Fatalf("overlay-only root/service interpolation or bare entry resolution failed: project=%s ONLY=%s MODE=%s", bundle.Project.Name, *bundle.Project.Services["worker"].Environment["ONLY"], *bundle.Project.Services["worker"].Environment["MODE"])
	}
}

func TestEnvironmentOverlayValidation(t *testing.T) {
	root := t.TempDir()
	overlay := filepath.Join(root, "target")
	if err := os.MkdirAll(overlay, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotEnvironment("", overlay, []string{"worker"}); err == nil {
		t.Fatal("empty selected directory must fail")
	}
	put(t, filepath.Join(overlay, ".env.unrelated"), "VALUE=irrelevant\n")
	if _, err := snapshotEnvironment("", overlay, []string{"worker"}); err == nil {
		t.Fatal("unrelated file does not count as applicable")
	}
	put(t, filepath.Join(overlay, ".env.worker"), "")
	snapshot, err := snapshotEnvironment("", overlay, []string{"worker", "control"})
	if err != nil {
		t.Fatal(err)
	}
	values, err := snapshot.load("control", nil)
	if err != nil || len(values) != 0 {
		t.Fatal("missing individual overlays must be allowed")
	}
	put(t, filepath.Join(overlay, ".env.worker"), "BROKEN sensitive-marker\n")
	if _, err := snapshotEnvironment("", overlay, []string{"worker"}); err == nil || !strings.Contains(err.Error(), "line 1") || strings.Contains(err.Error(), "sensitive-marker") {
		t.Fatalf("unsafe validation error: %v", err)
	}
}

func TestEnvironmentOverlayBeforeConfigReads(t *testing.T) {
	root := t.TempDir()
	base, overlay := filepath.Join(root, "normal"), filepath.Join(root, "target")
	put(t, filepath.Join(base, ".env"), "CONFIG_DIR=./config/missing\n")
	put(t, filepath.Join(overlay, ".env.worker"), "CONFIG_DIR=./config/target\n")
	put(t, filepath.Join(root, "config", "target", "app.txt"), "synthetic target config")
	filename := filepath.Join(root, "compose.yaml")
	put(t, filename, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    volumes: ['${CONFIG_DIR:?required}/app.txt:/app']\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: base, EnvOverlayPath: overlay})
	if err != nil {
		t.Fatal(err)
	}
	if string(bundle.Metadata.Configs["worker"][0].Files[0].Content) != "synthetic target config" {
		t.Fatal("config read used normal path rather than overlaid path")
	}
}

func TestEnvironmentOverlayDoesNotHideParsingErrors(t *testing.T) {
	root := t.TempDir()
	base, overlay := filepath.Join(root, "normal"), filepath.Join(root, "target")
	put(t, filepath.Join(base, ".env"), "VALUE=${MISSING:?sensitive-marker}\n")
	put(t, filepath.Join(overlay, ".env"), "VALUE=target\n")
	snapshot, err := snapshotEnvironment(base, overlay, []string{"worker"})
	if err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []map[string]string{nil, {"VALUE": "explicit"}} {
		_, err := snapshot.load("worker", explicit)
		if err == nil || strings.Contains(err.Error(), "sensitive-marker") || !strings.Contains(err.Error(), "value withheld") {
			t.Fatalf("lower parse errors must not be hidden or leak values: %v", err)
		}
	}
}

func TestEnvironmentOverlayCannotBypassSecurityValidation(t *testing.T) {
	root := t.TempDir()
	overlay := filepath.Join(root, "target")
	put(t, filepath.Join(overlay, ".env"), "SECURITY_OPT=apparmor=synthetic-profile-withheld\n")
	filename := filepath.Join(root, "compose.yaml")
	put(t, filename, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    security_opt: ['${SECURITY_OPT}']\n    volumes: ['./config/missing:/config']\n")
	for _, partial := range []bool{false, true} {
		_, err := LoadBundle(context.Background(), Options{Filename: filename, EnvOverlayPath: overlay, AllowUnsupported: partial})
		if err == nil || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
			t.Fatalf("overlay bypassed early security validation: %v", err)
		}
	}
}

func TestServiceBareEnvironmentBeatsGenericWithoutOverlay(t *testing.T) {
	for _, field := range []string{"[ONLY, 'LITERAL=fixed']", "{ONLY: null, LITERAL: fixed}"} {
		root := t.TempDir()
		base := filepath.Join(root, "normal")
		put(t, filepath.Join(base, ".env"), "ONLY=generic\nLITERAL=must-not-replace\n")
		put(t, filepath.Join(base, ".env.worker"), "ONLY=service\n")
		filename := filepath.Join(root, "compose.yaml")
		put(t, filename, "services:\n  worker:\n    image: example.invalid/synthetic:1\n    environment: "+field+"\n")
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: base})
		if err != nil {
			t.Fatal(err)
		}
		env := bundle.Project.Services["worker"].Environment
		if *env["ONLY"] != "service" || *env["LITERAL"] != "fixed" {
			t.Fatal("normal service context lost to generic normalization")
		}
	}
}
