package labctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const accessFixture = `
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: access-0123456789abcdef01234567
  namespace: tools-demo
automountServiceAccountToken: false
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: access-0123456789abcdef01234567-cluster
rules:
  - apiGroups: [""]
    resources: [pods]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: access-0123456789abcdef01234567-cluster
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: access-0123456789abcdef01234567-cluster
subjects:
  - kind: ServiceAccount
    name: access-0123456789abcdef01234567
    namespace: tools-demo
`

func accessManifest() string {
	return strings.Replace(generatedFixture, "  replicas: 1\n", `  replicas: 1
  template:
    spec:
      serviceAccountName: access-0123456789abcdef01234567
      automountServiceAccountToken: true
`, 1) + accessFixture
}

func TestKubernetesAccessLifecycle(t *testing.T) {
	c, f, o := kubeFixture(t)
	f.generated = accessManifest()
	invokeKube(t, c, f, o, "up")
	paths, _ := filepath.Glob(filepath.Join(o.StateDir, "*.json"))
	data, _ := os.ReadFile(paths[0])
	var receipt stackReceipt
	if json.Unmarshal(data, &receipt) != nil || !validReceiptResources(receipt.Resources) {
		t.Fatal("RBAC missing from valid receipt")
	}
	seen := map[string]bool{}
	for _, call := range f.calls {
		if call.object == nil || strings.Contains(strings.Join(call.args, " "), "--dry-run=server") {
			continue
		}
		kind := reference(call.object).Kind
		if kind == "ClusterRoleBinding" && (!seen["ServiceAccount"] || !seen["ClusterRole"]) {
			t.Fatal("binding before identity/role")
		}
		if kind == "Deployment" && !seen["ClusterRoleBinding"] {
			t.Fatal("workload before access boundary")
		}
		seen[kind] = true
	}
	before := len(f.objects)
	invokeKube(t, c, f, o, "down")
	if len(f.objects) != before {
		t.Fatal("down removed access resources")
	}
	invokeKube(t, c, f, o, "up")
	// Ownership replacement of a cluster-wide binding must fail before writes.
	for _, object := range f.objects {
		if reference(object).Kind == "ClusterRoleBinding" {
			object.metadata()["uid"] = "foreign"
		}
	}
	if err := c.KubernetesService(context.Background(), f, "down", "tools/demo", o); err == nil {
		t.Fatal("foreign RBAC accepted")
	}
}

func TestKubernetesAccessBoundary(t *testing.T) {
	for name, modify := range map[string]func(string) string{
		"secret":   func(s string) string { return strings.Replace(s, "resources: [pods]", "resources: [secrets]", 1) },
		"wildcard": func(s string) string { return strings.Replace(s, "verbs: [get, list]", `verbs: ["*"]`, 1) },
		"write":    func(s string) string { return strings.Replace(s, "verbs: [get, list]", "verbs: [create]", 1) },
		"foreign-subject": func(s string) string {
			return strings.Replace(s, "    namespace: tools-demo", "    namespace: foreign", 1)
		},
		"foreign-role": func(s string) string { return strings.Replace(s, "  kind: ClusterRole", "  kind: Role", 1) },
		"non-resource": func(s string) string { return strings.Replace(s, "resources: [pods]", "nonResourceURLs: [/]", 1) },
		"aggregation":  func(s string) string { return strings.Replace(s, "rules:\n", "aggregationRule: {}\nrules:\n", 1) },
		"cluster-namespace": func(s string) string {
			return strings.Replace(s, "kind: ClusterRole\nmetadata:\n", "kind: ClusterRole\nmetadata:\n  namespace: tools-demo\n", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := &kubernetesBackend{}
			if _, err := b.decode([]byte(modify(accessManifest()))); err == nil {
				t.Fatal("unsafe access accepted")
			}
		})
	}
}

func TestKubernetesAccessPreflightAndCollision(t *testing.T) {
	for _, collision := range []bool{false, true} {
		c, f, o := kubeFixture(t)
		f.generated = accessManifest()
		if collision {
			b := &kubernetesBackend{}
			objects, err := b.decode([]byte(f.generated))
			if err != nil {
				t.Fatal(err)
			}
			for _, object := range objects {
				if reference(object).Kind == "ClusterRole" {
					object.metadata()["uid"] = "foreign"
					object.metadata()["labels"] = map[string]any{}
					f.objects[reference(object).key()] = object
				}
			}
		} else {
			f.failDryRun = true
		}
		if err := c.KubernetesService(context.Background(), f, "up", "tools/demo", o); err == nil {
			t.Fatal("failure accepted")
		}
		for _, object := range f.objects {
			if reference(object).Kind == "Deployment" {
				t.Fatal("started despite failure")
			}
		}
	}
}

func TestKubernetesNamespaceAccess(t *testing.T) {
	manifest := strings.ReplaceAll(accessManifest(), "ClusterRole", "Role")
	manifest = strings.ReplaceAll(manifest, "-cluster", "-namespace")
	for _, kind := range []string{"Role", "RoleBinding"} {
		manifest = strings.Replace(manifest, "kind: "+kind+"\nmetadata:\n", "kind: "+kind+"\nmetadata:\n  namespace: tools-demo\n", 1)
	}
	c, f, o := kubeFixture(t)
	f.generated = manifest
	invokeKube(t, c, f, o, "up")
	invokeKube(t, c, f, o, "down")
	invokeKube(t, c, f, o, "up")
}

func TestKubernetesRealKonverterAccess(t *testing.T) {
	binary := os.Getenv("KONVERTER_BIN")
	if binary == "" {
		t.Skip("set an absolute KONVERTER_BIN to test real access conversion")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("KONVERTER_BIN must be absolute")
	}
	c, f, o := kubeFixture(t)
	directory := filepath.Join(c.DockerStacks, "tools", "demo")
	writeFile(t, filepath.Join(directory, "demo.yaml"), `name: demo
services:
  demo:
    image: example.invalid/demo:1
    restart: always
    volumes: ['./config:/app/config']
    labels:
      traefik.enable: "true"
      traefik.http.routers.demo.rule: Host("demo.example.invalid")
      traefik.http.services.demo.loadbalancer.server.port: "8080"
      homepage.name: Demo
      homepage.group: Test
      homepage.href: https://demo.example.invalid/
`)
	writeFile(t, filepath.Join(directory, "config", "mode.yaml"), "mode: disabled\n")
	writeFile(t, filepath.Join(directory, "kubernetes-config", "mode.yaml"), "mode: cluster\n")
	writeFile(t, filepath.Join(directory, "kubernetes.yaml"), "version: 1\naccess: kubernetes-access.yaml\nconfigFiles:\n  demo:\n    - target: /app/config/mode.yaml\n      source: kubernetes-config/mode.yaml\n")
	writeFile(t, filepath.Join(directory, "kubernetes-access.yaml"), `version: 1
services:
  demo:
    automountServiceAccountToken: true
    permissions:
      - scope: cluster
        rules:
          - apiGroups: [""]
            resources: [pods]
            verbs: [get, list]
      - scope: namespace
        rules:
          - apiGroups: [""]
            resources: [services]
            verbs: [get, list]
`)
	config := filepath.Join(c.Root, "converter.yaml")
	writeFile(t, config, "version: 1\nnamespace: tools-demo\nhomepageDiscovery: true\nstackProfile:\n  file: kubernetes.yaml\n  missing: error\n")
	o.ConverterConfigs = []string{config}
	commands := &realConversion{fake: f, binary: binary}
	for _, operation := range []string{"up", "down", "up"} {
		if err := c.KubernetesService(context.Background(), commands, operation, "tools/demo", o); err != nil {
			t.Fatal(err)
		}
	}
	kinds := map[string]bool{}
	replacementFound := false
	discoveryFound := false
	for _, object := range f.objects {
		kinds[reference(object).Kind] = true
		if reference(object).Kind == "ConfigMap" {
			data, _ := object["data"].(map[string]any)
			replacementFound = data["mode.yaml"] == "mode: cluster\n"
		}
		if reference(object).Kind == "IngressRoute" {
			annotations, _ := object.metadata()["annotations"].(map[string]any)
			discoveryFound = annotations["gethomepage.dev/name"] == "Demo" &&
				annotations["gethomepage.dev/pod-selector"] == "app.kubernetes.io/instance=demo,app.kubernetes.io/name=tools-demo"
		}
	}
	if !replacementFound {
		t.Fatal("real conversion lost configuration replacement")
	}
	if !discoveryFound {
		t.Fatal("real conversion lost discovery annotations")
	}
	for _, kind := range []string{"ServiceAccount", "Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding"} {
		if !kinds[kind] {
			t.Fatalf("real conversion missing %s", kind)
		}
	}
}
