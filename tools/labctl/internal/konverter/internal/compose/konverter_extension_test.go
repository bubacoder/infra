package compose

import (
	"context"
	"strings"
	"testing"
)

func TestKonverterExtensionProjectsPolicies(t *testing.T) {
	filename := writeCompose(t, `services:
  worker:
    image: example.invalid/worker:1
    x-kubernetes:
      rollout:
        strategy: recreate
      connections:
        db:
          service: database/postgresql
          ports: "5432/tcp"
`)
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename})
	if err != nil {
		t.Fatal(err)
	}
	labels := bundle.Project.Services["worker"].Labels
	for key, expected := range map[string]string{
		"konverter.rollout.strategy":   "recreate",
		"konverter.connect.db.service": "database/postgresql",
		"konverter.connect.db.ports":   "5432/tcp",
	} {
		if labels[key] != expected {
			t.Fatalf("%s = %q, want %q", key, labels[key], expected)
		}
	}
}

func TestKonverterExtensionRejectsUnknownAndConflict(t *testing.T) {
	for _, extension := range []string{
		"x-kubernetes: {unknown: true}",
		"labels: {konverter.rollout.strategy: recreate}\n    x-kubernetes: {rollout: {strategy: recreate}}",
	} {
		filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1\n    "+extension+"\n")
		if _, err := LoadBundle(context.Background(), Options{Filename: filename}); err == nil {
			t.Fatalf("accepted %s", extension)
		}
	}
}

func TestOldExtensionIsRejected(t *testing.T) {
	for _, extension := range []string{
		"x-konverter: {hostNetwork: true}",
		"x-konverter: {}\n    x-kubernetes: {}",
	} {
		filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1\n    "+extension+"\n")
		_, err := LoadBundle(context.Background(), Options{Filename: filename})
		if err == nil || !strings.Contains(err.Error(), "x-konverter has been renamed to x-kubernetes") {
			t.Fatalf("expected migration error, got %v", err)
		}
	}
}

func TestEmbeddedLoggingAppliesWhenDeclared(t *testing.T) {
	filename := writeCompose(t, `services:
  worker:
    image: busybox:1
    x-kubernetes:
      applicationLogging:
        relayDisabled: true
`)
	bundle, err := LoadBundle(context.Background(), Options{Filename: filename})
	if err != nil || !bundle.Metadata.LogRelayDisabled["worker"] {
		t.Fatalf("embedded logging not applied: %v", err)
	}
}
