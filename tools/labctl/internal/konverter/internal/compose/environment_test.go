package compose

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClusterEnvironmentPrecedence(t *testing.T) {
	root := t.TempDir()
	cluster := filepath.Join(root, "cluster")
	put(t, filepath.Join(root, ".env"), "VALUE=parent\nPARENT=parent\n")
	put(t, filepath.Join(cluster, ".env"), "VALUE=cluster\nCLUSTER=cluster\n")
	put(t, filepath.Join(root, ".env.worker"), "VALUE=parent-service\nSERVICE=parent-service\n")
	put(t, filepath.Join(cluster, ".env.worker"), "VALUE=cluster-service\n")
	t.Setenv("VALUE", "ambient")
	values, err := loadEnvironment(cluster, "worker", nil)
	if err != nil || values["VALUE"] != "cluster-service" || values["PARENT"] != "parent" || values["CLUSTER"] != "cluster" || values["SERVICE"] != "parent-service" {
		t.Fatalf("incorrect four-file precedence: %v %+v", err, values)
	}
	values, err = loadEnvironment(cluster, "worker", map[string]string{"VALUE": "explicit"})
	if err != nil || values["VALUE"] != "explicit" {
		t.Fatal("explicit CLI inputs must win")
	}
}

func TestStrictDotenvLocationsDoNotLeakValues(t *testing.T) {
	for _, bad := range []string{"BROKEN LINE sensitive-marker", "MISSING_EQUALS", "1BAD=sensitive-marker", "KEY='sensitive-marker", "KEY=\"sensitive-marker\" trailing"} {
		dir := t.TempDir()
		put(t, filepath.Join(dir, ".env"), "# comment\n"+bad+"\n")
		_, err := loadEnvironment(dir, "worker", nil)
		if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "sensitive-marker") {
			t.Fatalf("unsafe or unhelpful dotenv error: %v", err)
		}
	}
}

func TestDotenvValues(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, ".env"), "export EMPTY=\nSINGLE='literal $HOME'\nMULTI=\"line1\nline2\"\nBASE=hello\nEXPANDED=\"${BASE} world\" # comment\n")
	values, err := loadEnvironment(dir, "", nil)
	if err != nil || values["EMPTY"] != "" || values["SINGLE"] != "literal $HOME" || values["MULTI"] != "line1\nline2" || values["EXPANDED"] != "hello world" {
		t.Fatalf("incorrect dotenv decoding: %v %+v", err, values)
	}
}

func TestDotenvCurrentFileBindingsOverrideEarlierFiles(t *testing.T) {
	root := t.TempDir()
	cluster := filepath.Join(root, "cluster")
	put(t, filepath.Join(root, ".env"), "BASE=parent\nINHERITED=parent-only\n")
	put(t, filepath.Join(cluster, ".env"), "BASE=cluster\nCOPY=${BASE}\nOTHER=${INHERITED}\n")
	values, err := loadEnvironment(cluster, "", nil)
	if err != nil || values["COPY"] != "cluster" || values["OTHER"] != "parent-only" {
		t.Fatalf("current-file bindings must take precedence during expansion: %v %v", err, values)
	}
	values, err = loadEnvironment(cluster, "", map[string]string{"BASE": "explicit"})
	if err != nil || values["COPY"] != "explicit" {
		t.Fatal("explicit inputs must still take highest expansion precedence")
	}
}

func TestServiceEnvironmentBeforeConfigRead(t *testing.T) {
	root := t.TempDir()
	cluster := filepath.Join(root, "cluster")
	put(t, filepath.Join(cluster, ".env.worker"), "CONFIG_DIR=./config/worker\nMYDOMAIN=worker.example.invalid\n")
	put(t, filepath.Join(cluster, ".env.other"), "CONFIG_DIR=./config/other\nMYDOMAIN=other.example.invalid\n")
	for _, service := range []string{"worker", "other"} {
		put(t, filepath.Join(root, "config", service, "app.txt"), service)
	}
	filename := filepath.Join(root, "project.yaml")
	put(t, filename, "services:\n  worker:\n    image: nginx:stable\n    volumes: ['${CONFIG_DIR:?required}/app.txt:/app']\n  other:\n    image: nginx:stable\n    volumes: ['${CONFIG_DIR:?required}/app.txt:/app']\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: cluster})
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"worker", "other"} {
		if string(bundle.Metadata.Configs[service][0].Files[0].Content) != service {
			t.Fatal("config path used wrong service environment")
		}
	}
}

func TestAnchoredConfigPathsUseServiceEnvironment(t *testing.T) {
	root := t.TempDir()
	cluster := filepath.Join(root, "cluster")
	put(t, filepath.Join(cluster, ".env.worker"), "CONFIG_DIR=./config/worker\n")
	put(t, filepath.Join(root, "config", "worker", "app.txt"), "worker")
	filename := filepath.Join(root, "compose.yaml")
	put(t, filename, "x-template: &template\n  image: nginx:stable\n  volumes: ['${CONFIG_DIR:?service config required}/app.txt:/app:ro']\nservices:\n  worker:\n    <<: *template\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename, ClusterEnvPath: cluster})
	if err != nil {
		t.Fatal(err)
	}
	if string(bundle.Metadata.Configs["worker"][0].Files[0].Content) != "worker" {
		t.Fatal("anchor used generic instead of service environment")
	}
}

func TestQuotedPrivilegeAndDuplicatePortsRejected(t *testing.T) {
	for _, fields := range []string{"privileged: 'false'", "ports: ['30080:80', '30080:80']", "volumes: ['/srv/data:/data:ro,rw']", "volumes: ['/srv/data:/data:mystery']"} {
		filename := writeCompose(t, "services:\n  worker:\n    image: nginx:stable\n    "+fields+"\n")
		if _, err := Load(context.Background(), Options{Filename: filename}); err == nil {
			t.Fatalf("expected strict validation: %s", fields)
		}
	}
}
