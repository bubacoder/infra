package compose

import (
	"bytes"
	"fmt"
	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/regularfile"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/types"
)

var serviceIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var dotenvLine = regexp.MustCompile(`line ([0-9]+)`)

func loadEnvironment(directory, service string, explicit map[string]string) (types.Mapping, error) {
	snapshot, err := snapshotEnvironment(directory, "", []string{service})
	if err != nil {
		return nil, err
	}
	return snapshot.load(service, explicit)
}

type environmentFile struct {
	filename string
	data     []byte
}

type environmentSnapshot struct {
	contexts map[string][]environmentFile
}

// snapshotEnvironment selects named inputs only, caching both existing and
// missing files. Shared bytes are parsed separately for each service context.
func snapshotEnvironment(directory, overlay string, services []string) (*environmentSnapshot, error) {
	for _, directory := range []string{directory, overlay} {
		if directory == "" {
			continue
		}
		info, err := os.Stat(directory)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, &os.PathError{Op: "load cluster environment", Path: directory, Err: fmt.Errorf("not a directory")}
		}
	}
	snapshot := &environmentSnapshot{contexts: map[string][]environmentFile{}}
	cache := map[string]environmentFile{}
	checked := map[string]bool{}
	overlayFound := false
	for _, service := range append([]string{""}, services...) {
		if _, exists := snapshot.contexts[service]; exists {
			continue
		}
		if service != "" && !serviceIdentifier.MatchString(service) {
			return nil, fmt.Errorf("invalid Compose service identifier for environment context")
		}
		snapshot.contexts[service] = nil
		var normalFiles, overlayFiles []string
		if directory != "" {
			normalFiles = []string{filepath.Join(filepath.Dir(filepath.Clean(directory)), ".env"), filepath.Join(directory, ".env")}
			if service != "" {
				normalFiles = append(normalFiles, filepath.Join(filepath.Dir(filepath.Clean(directory)), ".env."+service), filepath.Join(directory, ".env."+service))
			}
		}
		if overlay != "" {
			overlayFiles = []string{filepath.Join(overlay, ".env")}
			if service != "" {
				overlayFiles = append(overlayFiles, filepath.Join(overlay, ".env."+service))
			}
		}
		for index, filename := range append(normalFiles, overlayFiles...) {
			if !checked[filename] {
				checked[filename] = true
				data, err := regularfile.Read(filename)
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					return nil, err
				}
				if err := validateDotenv(data, filename); err != nil {
					return nil, err
				}
				cache[filename] = environmentFile{filename: filename, data: bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))}
			}
			if file, exists := cache[filename]; exists {
				snapshot.contexts[service] = append(snapshot.contexts[service], file)
				if index >= len(normalFiles) {
					overlayFound = true
				}
			}
		}
	}
	if overlay != "" && !overlayFound {
		return nil, fmt.Errorf("environment overlay directory %s has no applicable .env or .env.<service-key> files", overlay)
	}
	return snapshot, nil
}

func (snapshot *environmentSnapshot) load(service string, explicit map[string]string) (types.Mapping, error) {
	merged := types.Mapping{}
	for _, file := range snapshot.contexts[service] {
		// Explicit inputs remain highest priority even during file expansion.
		err := dotenv.ParseWithFormat(bytes.NewReader(file.data), file.filename, merged, func(key string) (string, bool) {
			v, ok := explicit[key]
			return v, ok
		}, dotenv.DotEnv)
		if err != nil {
			line := "1"
			if match := dotenvLine.FindStringSubmatch(err.Error()); match != nil {
				line = match[1]
			}
			return nil, fmt.Errorf("invalid dotenv binding in %s at line %s (value withheld)", file.filename, line)
		}
	}
	maps.Copy(merged, explicit)
	return merged, nil
}

// Bind bare/null entries before compose-go's normalization can fill them from
// the project's generic environment instead of this service's explicit context.
func resolveBareEnvironment(service map[string]any, env types.Mapping) {
	switch entries := service["environment"].(type) {
	case map[string]any:
		for key, value := range entries {
			if value == nil {
				if resolved, exists := env[key]; exists {
					entries[key] = resolved
				}
			}
		}
	case []any:
		for index, value := range entries {
			key, ok := value.(string)
			if !ok || strings.Contains(key, "=") {
				continue
			}
			if resolved, exists := env[key]; exists {
				entries[index] = key + "=" + resolved
			}
		}
	}
}

// Validate statement boundaries without including values in diagnostics. The
// Compose dotenv parser handles decoding/interpolation but permits bare keys,
// YAML-style colons, and trailing quoted-value garbage that our contract rejects.
func validateDotenv(data []byte, filename string) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("dotenv file %s must be UTF-8", filename)
	}
	s := strings.TrimPrefix(string(data), "\ufeff")
	line := 1
	bindingLine := 1
	bad := func() error {
		return fmt.Errorf("invalid dotenv binding in %s at line %d (expected KEY=value; value withheld)", filename, bindingLine)
	}
	for i := 0; i < len(s); {
		if s[i] == '\n' {
			line++
			i++
			continue
		}
		if strings.ContainsRune(" \t\r", rune(s[i])) {
			i++
			continue
		}
		if s[i] == '#' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		if strings.HasPrefix(s[i:], "export ") || strings.HasPrefix(s[i:], "export\t") {
			i += 6
			for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
		}
		bindingLine = line
		start := i
		for i < len(s) && ((s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z') || s[i] == '_' || (i > start && s[i] >= '0' && s[i] <= '9')) {
			i++
		}
		if i == start {
			return bad()
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i == len(s) || s[i] != '=' {
			return bad()
		}
		i++
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && (s[i] == '\'' || s[i] == '"') {
			quote := s[i]
			i++
			closed := false
			for i < len(s) {
				if s[i] == '\\' && i+1 < len(s) {
					if s[i+1] == '\n' {
						line++
					}
					i += 2
					continue
				}
				if s[i] == quote {
					i++
					closed = true
					break
				}
				if s[i] == '\n' {
					line++
				}
				i++
			}
			if !closed {
				return bad()
			}
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r') {
				i++
			}
			if i < len(s) && s[i] != '#' && s[i] != '\n' {
				return bad()
			}
		}
		for i < len(s) && s[i] != '\n' {
			i++
		}
	}
	return nil
}

func checkDuplicatePorts(value any) error {
	ports, _ := value.([]any)
	used := map[string]bool{}
	for _, entry := range ports {
		var parsed []types.ServicePortConfig
		switch entry := entry.(type) {
		case string:
			var err error
			parsed, err = types.ParsePortConfig(entry)
			if err != nil {
				return err
			}
		case int:
			var err error
			parsed, err = types.ParsePortConfig(fmt.Sprint(entry))
			if err != nil {
				return err
			}
		case map[string]any:
			published := fmt.Sprint(entry["published"])
			if entry["published"] == nil {
				published = fmt.Sprint(entry["target"])
			}
			protocol, _ := entry["protocol"].(string)
			parsed = []types.ServicePortConfig{{Published: published, Protocol: protocol}}
		}
		for _, port := range parsed {
			published := port.Published
			if published == "" {
				published = fmt.Sprint(port.Target)
			}
			protocol := port.Protocol
			if protocol == "" {
				protocol = "tcp"
			}
			key := protocol + ":" + published
			if used[key] {
				return fmt.Errorf("duplicate published port %s", published)
			}
			used[key] = true
		}
	}
	return nil
}
