package projectinput

import (
	"strings"
	"testing"
)

func TestParseTmpfsSizes(t *testing.T) {
	for _, tc := range []struct {
		value string
		bytes int64
	}{
		{"/scratch", 0}, {"/scratch:size=1", 1}, {"/scratch:size=4096", 4096},
		{"/scratch:size=4k", 4096}, {"/scratch:size=4K", 4096},
		{"/scratch:size=4m", 4 * 1024 * 1024}, {"/scratch:size=4M", 4 * 1024 * 1024},
		{"/scratch:size=1g", 1024 * 1024 * 1024}, {"/scratch:size=1G", 1024 * 1024 * 1024},
		{"/scratch:size=9223372036854775807", 1<<63 - 1},
	} {
		target, size, err := ParseTmpfs(tc.value)
		if err != nil || target != "/scratch" || (tc.bytes == 0 && size != nil) || (tc.bytes > 0 && (size == nil || *size != tc.bytes)) {
			t.Fatalf("wrong tmpfs parse: %v", err)
		}
	}
	for _, value := range []string{"/scratch:size=8589934592g", "/scratch:size=4Mi", "/scratch:size=+4m", "/scratch:size=4mb", "/scratch:size=4 m", "/scratch:mode=synthetic-withheld"} {
		if _, _, err := ParseTmpfs(value); err == nil || strings.Contains(err.Error(), "synthetic-withheld") {
			t.Fatal("unsupported size/options accepted or values exposed")
		}
	}
}
