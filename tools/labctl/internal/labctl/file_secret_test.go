package labctl

import (
	"path/filepath"
	"testing"
)

func TestSharedComposeFileSecret(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	writeFile(t, path, "services:\n  server:\n    secrets: [shared]\n  worker:\n    secrets:\n      - source: shared\n        target: /run/secrets/password\nsecrets:\n  shared:\n    file: ${PASSWORD_PATH}\n")
	settings := kubernetesSettings{Secrets: map[string]secretFileReference{
		"PASSWORD_PATH": {File: "private/password", ComposeSecret: "shared"},
	}}
	o := resolveKubernetesSettings(dir, kubernetesSettings{}, settings, KubernetesOptions{})
	if err := resolveComposeSecrets(path, dir, nil, settings.Secrets, &o); err != nil {
		t.Fatal(err)
	}
	if o.SecretFiles["shared-credentials"]["value"] != filepath.Join(dir, "private/password") ||
		o.SecretMounts["shared"] != (secretReference{Name: "shared-credentials", Key: "value"}) ||
		len(o.SecretEnvironment) != 0 {
		t.Fatal("file secret mapping must not require reading private files or inject environment values")
	}
	writeFile(t, filepath.Join(dir, "password"), "synthetic-password")
	env, err := resolveDockerSettings(dir, dockerSettings{}, dockerSettings{Secrets: map[string]secretFileReference{
		"PASSWORD_PATH": {File: "password", ComposeSecret: "shared"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if env["PASSWORD_PATH"] != filepath.Join(dir, "password") {
		t.Fatal("Compose must receive only the source path")
	}
}

func TestComposeFileAndEnvironmentSecretNameCollision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	writeFile(t, path, "services:\n  server:\n    environment: {PASSWORD: x, value: y}\n    secrets: [server]\nsecrets:\n  server:\n    file: ${FILE_PATH}\n")
	for i := 0; i < 50; i++ {
		settings := kubernetesSettings{Secrets: map[string]secretFileReference{
			"FILE_PATH": {File: "mounted", ComposeSecret: "server"},
			"PASSWORD":  {File: "environment"},
		}}
		o := resolveKubernetesSettings(dir, kubernetesSettings{}, settings, KubernetesOptions{})
		if err := resolveComposeSecrets(path, dir, nil, settings.Secrets, &o); err != nil {
			t.Fatal(err)
		}
		if len(o.SecretFiles["server-credentials"]) != 2 || o.SecretFiles["server-credentials"]["value"] != filepath.Join(dir, "mounted") ||
			o.SecretFiles["server-credentials"]["PASSWORD"] != filepath.Join(dir, "environment") {
			t.Fatal("nonconflicting file and environment entries must both survive")
		}
		settings.Secrets["value"] = secretFileReference{File: "conflict"}
		o = resolveKubernetesSettings(dir, kubernetesSettings{}, settings, KubernetesOptions{})
		if err := resolveComposeSecrets(path, dir, nil, settings.Secrets, &o); err == nil {
			t.Fatal("conflicting value key must fail")
		}
	}
}
