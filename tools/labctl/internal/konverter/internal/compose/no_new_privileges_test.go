package compose

import (
	"context"
	"strings"
	"testing"
)

func TestSecurityOptionsRejectBeforeReferencedConfigReads(t *testing.T) {
	for _, option := range []string{"seccomp=synthetic-profile-withheld", "${SYNTHETIC_SECURITY_OPT}"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    security_opt: ['"+option+"']\n    volumes: ['./config/does-not-exist:/config']\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"SYNTHETIC_SECURITY_OPT": "seccomp=synthetic-profile-withheld"}})
			if err == nil || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
				t.Fatalf("security options must fail before config reads, without values: %v", err)
			}
		}
	}
}

func TestSecurityOptionsInterpolation(t *testing.T) {
	filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    security_opt: ['${SYNTHETIC_SECURITY_OPT}']\n")
	project, err := Load(context.Background(), Options{Filename: filename, Environment: map[string]string{"SYNTHETIC_SECURITY_OPT": "no-new-privileges:true"}})
	if err != nil || project.Services["worker"].SecurityOpt[0] != "no-new-privileges:true" {
		t.Fatalf("explicit supported interpolation lost: %v", err)
	}
}
