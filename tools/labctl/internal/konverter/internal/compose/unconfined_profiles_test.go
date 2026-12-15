package compose

import (
	"context"
	"strings"
	"testing"
)

func TestProfilesRejectedBeforeConfigReads(t *testing.T) {
	for _, options := range []string{
		"['seccomp:unconfined', 'seccomp=unconfined']",
		"['seccomp:unconfined', 'seccomp:unconfined']",
		"['apparmor:unconfined', '${PROFILE}']",
		"['seccomp:unconfined', 'apparmor=synthetic-profile-withheld']",
		"['${PROFILE}', 'apparmor=unconfined']",
		"[false]", "{seccomp: unconfined}",
		"['${PROFILE}', '${PROFILE}']",
	} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    security_opt: "+options+"\n    volumes: ['./config/missing:/config']\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"PROFILE": "apparmor=unconfined"}})
			if err == nil || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
				t.Fatalf("profile validation must precede config reads: %v", err)
			}
		}
	}
}

func TestUnsupportedInterpolatedProfileBeforeConfigReads(t *testing.T) {
	for _, partial := range []bool{false, true} {
		filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    security_opt: ['${PROFILE}']\n    volumes: ['./config/missing:/config']\n")
		_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"PROFILE": "apparmor=synthetic-profile-withheld"}})
		if err == nil || !strings.Contains(err.Error(), "services.worker.security_opt") || strings.Contains(err.Error(), "synthetic-profile-withheld") {
			t.Fatalf("interpolated custom profile must fail before config reads: %v", err)
		}
	}
}

func TestProfilesExplicitInterpolation(t *testing.T) {
	filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    security_opt: ['${PROFILE}', 'no-new-privileges:true']\n")
	for _, option := range []string{"seccomp:unconfined", "seccomp=unconfined", "apparmor:unconfined", "apparmor=unconfined"} {
		project, err := Load(context.Background(), Options{Filename: filename, Environment: map[string]string{"PROFILE": option}})
		if err != nil || len(project.Services["worker"].SecurityOpt) != 2 {
			t.Fatalf("supported interpolated profiles rejected: %v", err)
		}
	}
}
