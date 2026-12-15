package compose

import (
	"context"
	"strings"
	"testing"
)

func TestLegacyKonverterLabelsRejectedBeforeNormalization(t *testing.T) {
	for _, labels := range []string{
		"{konverter.rollout.strategy: recreate}",
		"['Konverter.Device-Profile=render']",
		"{konverter.host-network: 'true'}",
		"['konverter.connect.db.ports=5432/tcp', 'konverter.connect.db.ports=80/tcp']",
		"['konverter.connect.db.ports=5432/tcp', 'KONVERTER.CONNECT.DB.PORTS=80/tcp']",
		"{konverter.connect.db.ports: '5432/tcp', KONVERTER.CONNECT.DB.PORTS: '80/tcp'}",
	} {
		file := writeCompose(t, "services:\n  client:\n    image: busybox:1.37.0\n    labels: "+labels+"\n    volumes: ['./config/missing:/config']\n")
		for _, partial := range []bool{false, true} {
			_, err := LoadBundle(context.Background(), Options{Filename: file, NetworkPolicy: "cilium", AllowUnsupported: partial})
			if err == nil || !strings.Contains(err.Error(), "Konverter labels are no longer supported") {
				t.Fatalf("duplicate hidden by normalization/config read: %v", err)
			}
		}
	}
}

func TestConnectionLabelsListAndInterpolation(t *testing.T) {
	file := writeCompose(t, "services:\n  client:\n    image: busybox:1.37.0\n    x-kubernetes:\n      connections:\n        db:\n          service: ${DESTINATION}\n          ports: ${PORTS}\n")
	bundle, err := LoadBundle(context.Background(), Options{Filename: file, NetworkPolicy: "cilium", Environment: map[string]string{"DESTINATION": "database/postgresql", "PORTS": "5432/tcp"}})
	if err != nil {
		t.Fatal(err)
	}
	labels := bundle.Project.Services["client"].Labels
	if labels["konverter.connect.db.service"] != "database/postgresql" || labels["konverter.connect.db.ports"] != "5432/tcp" {
		t.Fatal("explicit connection label interpolation lost")
	}
}
