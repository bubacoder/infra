package compose

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReplacementSnapshot(t *testing.T) {
	directory := t.TempDir()
	put := func(name, contents string) {
		t.Helper()
		filename := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compose.yaml", "name: logging-test\nservices:\n  broker:\n    image: example.invalid/broker:1\n    restart: always\n    volumes: ['./config:/etc/broker']\n")
	put("config/broker.conf", "log_dest file /var/log/broker.log\n")
	put("kubernetes-config/broker.conf", "log_dest file /var/log/replaced.log\n")
	options := Options{Filename: filepath.Join(directory, "compose.yaml"), ConfigFiles: map[string][]ConfigFileReplacement{
		"broker": {{Target: "/etc/broker/broker.conf", Source: "kubernetes-config/broker.conf"}},
	}}
	bundle, err := LoadBundle(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	put("kubernetes-config/broker.conf", "modified after snapshot\n")
	file := bundle.Metadata.Configs["broker"][0].Files[0]
	if !bytes.Equal(file.Content, []byte("log_dest file /var/log/replaced.log\n")) {
		t.Fatal("snapshot lost original replacement bytes")
	}
	if file.ReplacementSource == "" {
		t.Fatal("replacement source missing from output protection metadata")
	}
}
