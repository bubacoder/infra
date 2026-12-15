package compose

import (
	"context"
	"strings"
	"testing"
)

func TestUnsupportedPullPoliciesRejectBeforeConfigReads(t *testing.T) {
	for _, policy := range []string{"build", "daily", "every_12h", "${SYNTHETIC_POLICY}"} {
		for _, partial := range []bool{false, true} {
			filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    pull_policy: '"+policy+"'\n    volumes: ['./config/does-not-exist:/config']\n")
			_, err := LoadBundle(context.Background(), Options{Filename: filename, AllowUnsupported: partial, Environment: map[string]string{"SYNTHETIC_POLICY": "build"}})
			if err == nil || !strings.Contains(err.Error(), "services.worker.pull_policy") {
				t.Fatalf("unsupported policy must fail before config reads: %v", err)
			}
		}
	}
}

func TestPullPolicyExplicitInterpolation(t *testing.T) {
	for _, policy := range []string{"always", "never", "missing"} {
		filename := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37.0\n    pull_policy: '${SYNTHETIC_POLICY}'\n")
		project, err := Load(context.Background(), Options{Filename: filename, Environment: map[string]string{"SYNTHETIC_POLICY": policy}})
		if err != nil || project.Services["worker"].PullPolicy != policy {
			t.Fatalf("explicit policy interpolation lost: %v", err)
		}
	}
}
