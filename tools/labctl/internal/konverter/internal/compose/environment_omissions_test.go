package compose

import (
	"context"
	"reflect"
	"testing"
)

func TestOmitEnvironmentBeforeInterpolation(t *testing.T) {
	path := writeCompose(t, `services:
  z-worker:
    image: busybox:1.37
    environment: ["OMIT=${UNSET:?must not interpolate}", "KEEP=value"]
  a-worker:
    image: busybox:1.37
    environment:
      OMIT: ${UNSET:?must not interpolate}
      KEEP: value
`)
	bundle, err := LoadBundle(context.Background(), Options{
		Filename: path,
		OmitEnvironment: map[string][]string{
			"z-worker": {"OMIT"},
			"a-worker": {"OMIT"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range bundle.Project.ServiceNames() {
		env := bundle.Project.Services[name].Environment
		if _, exists := env["OMIT"]; exists {
			t.Fatal("omitted environment entry survived loading")
		}
		if len(env) != 1 || env["KEEP"] == nil || *env["KEEP"] != "value" {
			t.Fatal("unselected environment entry changed")
		}
	}
	var paths []string
	for _, entry := range bundle.Metadata.Diagnostics {
		if entry.Code == "explicit-omission" {
			paths = append(paths, entry.Path)
		}
	}
	if !reflect.DeepEqual(paths, []string{"services.a-worker.environment", "services.z-worker.environment"}) {
		t.Fatalf("unexpected omission diagnostic order: %v", paths)
	}
}

func TestOmitEnvironmentValidation(t *testing.T) {
	path := writeCompose(t, "services:\n  worker:\n    image: busybox:1.37\n    environment: {OMIT: value}\n")
	for _, test := range []struct {
		names []string
		want  string
	}{
		{nil, "omitEnvironment requires nonempty variable lists"},
		{[]string{""}, "omitEnvironment requires nonempty variable names"},
		{[]string{"OMIT", "OMIT"}, "omitEnvironment requires unique variable names"},
		{[]string{"MISSING"}, "omitEnvironment: secretEnvironment: selected environment variable must occur exactly once"},
	} {
		_, err := LoadBundle(context.Background(), Options{
			Filename: path, OmitEnvironment: map[string][]string{"worker": test.names},
		})
		if err == nil || err.Error() != test.want {
			t.Fatalf("got %v, want %s", err, test.want)
		}
	}
}
