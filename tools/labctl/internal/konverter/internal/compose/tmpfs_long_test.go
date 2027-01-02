package compose

import (
	"context"
	"strings"
	"testing"
)

func TestLongTmpfsFailsBeforeConfigReads(t *testing.T) {
	for _, options := range []string{
		"tmpfs: {mode: 0}", "tmpfs: {mode: 01777}", "tmpfs: {size: 0}", "tmpfs: {size: -1}", "tmpfs: {uid: 1000}", "read_only: true", "source: data", "tmpfs: {size: '${SIZE}'}",
		"tmpfs: {size: 1.5}", "tmpfs: {size: true}", "tmpfs: {size: '9223372036854775808'}", "tmpfs: {size: '50%'}", "tmpfs: null", "bind: {propagation: shared}",
	} {
		filename := writeCompose(t, "services:\n  app:\n    image: busybox:1.37.0\n    volumes:\n      - {type: tmpfs, target: /scratch, "+options+"}\n      - ./config/missing:/etc/config\n")
		for _, partial := range []bool{false, true} {
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"SIZE": "0"}})
			if err == nil || !strings.Contains(err.Error(), "services.app.volumes") {
				t.Fatalf("must reject before config reads: %v", err)
			}
		}
	}
}

func TestLongTmpfsSizesAndInterpolation(t *testing.T) {
	for _, size := range []string{"4194304", "4m", "'${SIZE}'"} {
		filename := writeCompose(t, "services:\n  app:\n    image: busybox:1.37.0\n    volumes:\n      - {type: tmpfs, target: '${TARGET}', tmpfs: {size: "+size+"}}\n")
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, Environment: map[string]string{"SIZE": "4m", "TARGET": "/scratch"}})
		if err != nil {
			t.Fatal(err)
		}
		volume := bundle.Project.Services["app"].Volumes[0]
		if volume.Type != "tmpfs" || volume.Target != "/scratch" || volume.Tmpfs == nil || volume.Tmpfs.Size != 4194304 {
			t.Fatalf("long tmpfs size/target lost: %+v", volume)
		}
	}
}

func TestLongTmpfsRejectsDuplicatesBeforeNormalization(t *testing.T) {
	for _, extra := range []string{"      - {type: tmpfs, target: /scratch}\n", "      - data:/scratch\n"} {
		filename := writeCompose(t, "services:\n  app:\n    image: busybox:1.37.0\n    volumes:\n      - {type: tmpfs, target: /scratch}\n"+extra)
		if _, err := LoadBundle(context.Background(), Options{Filename: filename}); err == nil {
			t.Fatal("duplicate mount hidden by normalization")
		}
	}
	filename := writeCompose(t, "services:\n  app:\n    image: busybox:1.37.0\n    tmpfs: [/scratch]\n    volumes: [{type: tmpfs, target: /scratch}]\n")
	if _, err := LoadBundle(context.Background(), Options{Filename: filename}); err == nil {
		t.Fatal("mixed duplicate accepted")
	}
}
