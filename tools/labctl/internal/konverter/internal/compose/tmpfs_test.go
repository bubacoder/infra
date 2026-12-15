package compose

import (
	"context"
	"strings"
	"testing"
)

func TestTmpfsRejectsBeforeReferencedConfigReads(t *testing.T) {
	for _, value := range []string{"/scratch:uid=10001", "${SYNTHETIC_TMPFS}"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    tmpfs: ['"+value+"']\n    volumes: ['./config/does-not-exist:/config']\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"SYNTHETIC_TMPFS": "/scratch:uid=10001"}})
			if err == nil || !strings.Contains(err.Error(), "services.worker.tmpfs") {
				t.Fatalf("unsupported tmpfs must fail before config reads: %v", err)
			}
		}
	}
}

func TestTmpfsStringAndInterpolation(t *testing.T) {
	for _, value := range []string{"'${SYNTHETIC_TMPFS}'", "['${SYNTHETIC_TMPFS}']"} {
		filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    tmpfs: "+value+"\n")
		project, err := Load(context.Background(), Options{Filename: filename, Environment: map[string]string{"SYNTHETIC_TMPFS": "/scratch:size=4m"}})
		if err != nil || len(project.Services["worker"].Tmpfs) != 1 || project.Services["worker"].Tmpfs[0] != "/scratch:size=4m" {
			t.Fatalf("tmpfs normalization or explicit interpolation lost: %v", err)
		}
	}
}

func TestTmpfsDuplicatesRejectBeforeNormalization(t *testing.T) {
	filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    tmpfs: ['/scratch', '/scratch']\n")
	for _, partial := range []bool{false, true} {
		bundle, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial})
		if err == nil {
			t.Fatalf("duplicate tmpfs must not disappear during normalization: %d entries", len(bundle.Project.Services["worker"].Tmpfs))
		}
		if !strings.Contains(err.Error(), "services.worker.tmpfs") {
			t.Fatal(err)
		}
	}
}
