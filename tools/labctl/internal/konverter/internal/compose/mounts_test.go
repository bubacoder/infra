package compose

import (
	"context"
	"testing"
)

func TestMountOptionsRejectedBeforeConfigReads(t *testing.T) {
	for _, test := range []struct {
		options string
		want    string
	}{
		{"ro,rw", "service worker: contradictory/repeated mount access options"},
		{"rslave,rshared", "service worker: contradictory mount propagation"},
		{"unsupported", "service worker: unsupported mount option"},
	} {
		t.Run(test.options, func(t *testing.T) {
			path := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37\n    volumes:\n      - 'data:/data:"+test.options+"'\n      - './config/missing:/config:ro'\n")
			_, err := LoadBundle(context.Background(), Options{Filename: path})
			if err == nil || err.Error() != test.want {
				t.Fatalf("got %v, want %s", err, test.want)
			}
		})
	}
}
