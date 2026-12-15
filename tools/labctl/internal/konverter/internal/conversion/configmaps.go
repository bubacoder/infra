package conversion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/diagnostic"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type configReference struct{ Name, Key, Target string }
type configPlan struct {
	Objects     []*corev1.ConfigMap
	References  map[string]map[int][]configReference
	Diagnostics []diagnostic.Diagnostic
}

var ordinaryConfigKey = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

func configKey(key string) string {
	if ordinaryConfigKey.MatchString(key) && key != "." && !strings.HasPrefix(key, "..") && !strings.HasPrefix(key, "__path_") && len(key) <= 253 {
		return key
	}
	encoded := "__path_" + hex.EncodeToString([]byte(key))
	if len(encoded) > 253 {
		hash := sha256.Sum256([]byte(key))
		encoded = encoded[:188] + "_" + hex.EncodeToString(hash[:])
	}
	return encoded
}

func sortedStrings[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Allocate all names together, reserving literal names before disambiguating
// collisions. Hash identities must be project-relative, never checkout paths.
func allocateNames(proposed map[string]string) map[string]string {
	return allocateNamesWithLimit(proposed, 63)
}

func allocateNamesWithLimit(proposed map[string]string, limit int) map[string]string {
	counts := map[string]int{}
	for _, name := range proposed {
		counts[name]++
	}
	used := map[string]bool{}
	for name, count := range counts {
		if count == 1 {
			used[name] = true
		}
	}
	allocated := map[string]string{}
	for _, identity := range sortedStrings(proposed) {
		name := proposed[identity]
		if counts[name] > 1 {
			for counter := 0; ; counter++ {
				candidate := hashedName(name, fmt.Sprintf("%s:%d", identity, counter), limit)
				if !used[candidate] {
					name = candidate
					break
				}
			}
		}
		allocated[identity] = name
		used[name] = true
	}
	return allocated
}

func hashedName(base, identity string, limit int) string {
	clean := strings.Trim(invalidName.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if clean == "" {
		clean = "config"
	}
	if len(clean) > limit-17 {
		clean = strings.TrimRight(clean[:limit-17], "-")
	}
	hash := sha256.Sum256([]byte(identity))
	return clean + "-" + hex.EncodeToString(hash[:8])
}

func buildConfigPlan(project *types.Project, input *projectinput.Metadata, namespace string) (configPlan, error) {
	plan := configPlan{References: map[string]map[int][]configReference{}}
	if input == nil {
		return plan, nil
	}
	usage := map[string]map[string]bool{}
	relative := map[string]string{}
	for _, name := range project.ServiceNames() {
		for _, mount := range input.Configs[name] {
			if mount.VolumeIndex < 0 || mount.VolumeIndex >= len(project.Services[name].Volumes) {
				return plan, fmt.Errorf("invalid config snapshot volume index for %s", name)
			}
			for _, file := range mount.Files {
				if usage[file.Identity] == nil {
					usage[file.Identity] = map[string]bool{}
				}
				usage[file.Identity][name] = true
				if old, ok := relative[file.Identity]; !ok || file.Relative < old {
					relative[file.Identity] = file.Relative
				}
			}
		}
	}
	groupFor := func(name string, file projectinput.ConfigFile) string {
		if len(usage[file.Identity]) > 1 {
			return "file:" + relative[file.Identity]
		}
		return "service:" + name
	}
	proposed := map[string]string{}
	groups := map[string][]projectinput.ConfigFile{}
	for _, name := range project.ServiceNames() {
		for _, mount := range input.Configs[name] {
			for _, file := range mount.Files {
				group := groupFor(name, file)
				groups[group] = append(groups[group], file)
				candidate := name + "-config"
				if strings.HasPrefix(group, "file:") {
					base := path.Base(relative[file.Identity])
					candidate = strings.TrimSuffix(base, path.Ext(base)) + "-shared-config"
				}
				proposed[group] = kubeName(candidate)
			}
		}
	}
	names := allocateNames(proposed)
	for _, group := range sortedStrings(groups) {
		cm := &corev1.ConfigMap{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}, ObjectMeta: metav1.ObjectMeta{Name: names[group], Namespace: namespace, Labels: labels(namespace, names[group])}, Data: map[string]string{}, BinaryData: map[string][]byte{}}
		seen := map[string][]byte{}
		size := 0
		for _, file := range groups[group] {
			key := configKey(file.Key)
			if old, exists := seen[key]; exists {
				if !bytes.Equal(old, file.Content) {
					return plan, fmt.Errorf("conflicting config snapshots for ConfigMap %s key %s", cm.Name, key)
				}
				continue
			}
			seen[key] = file.Content
			size += len(file.Content)
			if size > 1024*1024 {
				return plan, fmt.Errorf("ConfigMap %s exceeds 1MiB; split the configuration or use a PersistentVolume", cm.Name)
			}
			if utf8.Valid(file.Content) {
				cm.Data[key] = string(file.Content)
			} else {
				cm.BinaryData[key] = bytes.Clone(file.Content)
			}
		}
		if size > 512*1024 {
			plan.Diagnostics = append(plan.Diagnostics, diagnostic.Diagnostic{Code: "large-config", Path: cm.Name, Message: "ConfigMap exceeds the 512KiB warning threshold"})
		}
		plan.Objects = append(plan.Objects, cm)
	}
	for _, name := range project.ServiceNames() {
		plan.References[name] = map[int][]configReference{}
		for _, mount := range input.Configs[name] {
			for _, file := range mount.Files {
				plan.References[name][mount.VolumeIndex] = append(plan.References[name][mount.VolumeIndex], configReference{Name: names[groupFor(name, file)], Key: configKey(file.Key), Target: file.Target})
			}
		}
	}
	return plan, nil
}
