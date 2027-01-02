package conversion

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

func labels(app, instance string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       app,
		"app.kubernetes.io/instance":   instance,
		"app.kubernetes.io/managed-by": "konverter",
	}
}

var invalidName = regexp.MustCompile(`[^a-z0-9-]+`)

// Every changed name gets an identity hash. Valid names remain untouched, while
// invalid or long names cannot collapse onto one another through sanitization.
func kubeName(original string) string {
	clean := strings.Trim(invalidName.ReplaceAllString(strings.ToLower(original), "-"), "-")
	if clean == original && len(clean) <= 63 && clean != "" {
		return clean
	}
	if len(clean) > 46 {
		clean = strings.TrimRight(clean[:46], "-")
	}
	if clean == "" {
		clean = "app"
	}
	hash := sha256.Sum256([]byte(original))
	return clean + "-" + hex.EncodeToString(hash[:8])
}

func serviceResourceName(name string) string {
	resource := kubeName(name)
	if resource[0] >= '0' && resource[0] <= '9' {
		return kubeName("svc-" + name)
	}
	return resource
}
