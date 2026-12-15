package projectinput

import (
	"errors"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ParseTmpfs validates the supported service.tmpfs string subset. Sizes are
// positive decimal bytes with optional binary k/m/g suffix, not Kube quantities.
// Values are never copied into errors. Both loading and conversion use this
// pure parser so unsupported options cannot trigger referenced-config reads.
func ParseTmpfs(value string) (string, *int64, error) {
	invalid := func() (string, *int64, error) {
		return "", nil, errors.New("tmpfs requires a clean absolute non-root path, optionally :size=positive decimal bytes with k/m/g suffix; other mount options, leading-zero sizes and control characters are unsupported")
	}
	target, options, hasOptions := strings.Cut(value, ":")
	if !utf8.ValidString(target) || !strings.HasPrefix(target, "/") || target == "/" || path.Clean(target) != target {
		return invalid()
	}
	for _, character := range target {
		if unicode.IsControl(character) {
			return invalid()
		}
	}
	if !hasOptions {
		return target, nil, nil
	}
	if !strings.HasPrefix(options, "size=") {
		return invalid()
	}
	size := strings.TrimPrefix(options, "size=")
	multiplier := int64(1)
	if len(size) > 0 {
		switch size[len(size)-1] {
		case 'k', 'K':
			multiplier = 1 << 10
		case 'm', 'M':
			multiplier = 1 << 20
		case 'g', 'G':
			multiplier = 1 << 30
		}
		if multiplier != 1 {
			size = size[:len(size)-1]
		}
	}
	if len(size) == 0 || size[0] == '0' {
		return invalid()
	}
	for _, character := range size {
		if character < '0' || character > '9' {
			return invalid()
		}
	}
	number, err := strconv.ParseInt(size, 10, 64)
	if err != nil || number <= 0 || number > math.MaxInt64/multiplier {
		return invalid()
	}
	bytes := number * multiplier
	return target, &bytes, nil
}
