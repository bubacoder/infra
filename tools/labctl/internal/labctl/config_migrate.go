package labctl

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// flattenServicesYAML changes only the services-list shape. YAML nodes preserve
// scalar styles, settings, notes and comments instead of round-tripping via maps.
func flattenServicesYAML(data []byte) ([]byte, bool, error) {
	return flattenServicesYAMLForMigration(data, false)
}

func flattenServicesYAMLForMigration(data []byte, deferValidation bool) ([]byte, bool, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if decoder.Decode(&doc) != nil {
		return nil, false, errors.New("invalid services YAML")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, false, errors.New("services configuration requires one YAML document")
	}
	var generic any
	if doc.Decode(&generic) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, false, errors.New("invalid or duplicate services YAML fields")
	}
	root := doc.Content[0]
	var services *yaml.Node
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == "services" {
			services = root.Content[i+1]
		}
	}
	if services == nil || services.Kind != yaml.SequenceNode {
		return nil, false, errors.New("expected a services sequence")
	}
	comments := func(values ...string) string {
		var nonempty []string
		for _, value := range values {
			if value != "" {
				nonempty = append(nonempty, value)
			}
		}
		return strings.Join(nonempty, "\n")
	}
	var flattened []*yaml.Node
	changed := false
	for _, entry := range services.Content {
		if entry.Kind != yaml.MappingNode || len(entry.Content) != 2 || entry.Content[0].Tag != "!!str" {
			return nil, false, errors.New("expected single-key services entries")
		}
		category, value := entry.Content[0], entry.Content[1]
		if value.Kind != yaml.SequenceNode {
			flattened = append(flattened, entry)
			continue
		}
		if len(value.Content) == 0 {
			return nil, false, errors.New("cannot migrate an empty legacy category")
		}
		changed = true
		for index, service := range value.Content {
			if service.Kind != yaml.MappingNode {
				return nil, false, errors.New("expected legacy service settings")
			}
			nameIndex := -1
			for i := 0; i < len(service.Content); i += 2 {
				if service.Content[i].Value == "name" {
					nameIndex = i
				}
			}
			if nameIndex < 0 || service.Content[nameIndex+1].Tag != "!!str" {
				return nil, false, errors.New("legacy service requires a string name")
			}
			nameKey, nameValue := service.Content[nameIndex], service.Content[nameIndex+1]
			if nameValue.Value == "" || strings.ContainsAny(nameValue.Value, "/\\") {
				return nil, false, errors.New("invalid legacy service name")
			}
			key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: category.Value + "/" + nameValue.Value,
				HeadComment: comments(nameKey.HeadComment, nameValue.HeadComment),
				LineComment: comments(nameKey.LineComment, nameValue.LineComment),
				FootComment: comments(nameKey.FootComment, nameValue.FootComment)}
			settings := *service
			settings.Content = append(append([]*yaml.Node{}, service.Content[:nameIndex]...), service.Content[nameIndex+2:]...)
			settings.HeadComment, settings.FootComment, settings.LineComment = "", "", ""
			newEntry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{key, &settings},
				HeadComment: comments(service.HeadComment, service.LineComment), FootComment: service.FootComment}
			if index == 0 {
				newEntry.HeadComment = comments(entry.HeadComment, category.HeadComment, value.HeadComment, newEntry.HeadComment)
				key.LineComment = comments(category.LineComment, value.LineComment, key.LineComment)
			}
			if index == len(value.Content)-1 {
				newEntry.FootComment = comments(newEntry.FootComment, entry.FootComment, category.FootComment, value.FootComment)
			}
			// Mapping/key line comments may be dropped by the YAML encoder,
			// especially with flow-style settings. Keep them above the entry.
			newEntry.HeadComment = comments(newEntry.HeadComment, key.HeadComment, key.LineComment)
			key.HeadComment, key.LineComment = "", ""
			flattened = append(flattened, newEntry)
		}
	}
	services.Content = flattened
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&doc); err != nil {
		return nil, false, errors.New("cannot encode migrated services YAML")
	}
	if err := encoder.Close(); err != nil {
		return nil, false, err
	}
	if deferValidation {
		if !changed {
			return data, false, nil
		}
		return out.Bytes(), true, nil
	}
	// Validate the destination format, including duplicate stacks and settings.
	var dockerConfig servicesConfig
	if err := decodeServicesYAML(out.Bytes(), &dockerConfig); err == nil && dockerConfig.Backend != "kubernetes" {
		if err := validateConfigBackend(dockerConfig.Backend, ""); err != nil {
			return nil, false, err
		}
		if dockerConfig.Version != 0 && dockerConfig.Version != 1 {
			return nil, false, errors.New("unsupported Docker services version")
		}
		if err := validateStackEntries(dockerConfig.Services); err != nil {
			return nil, false, err
		}
		if err := dockerConfig.Defaults.validate(); err != nil {
			return nil, false, err
		}
		for _, entry := range dockerConfig.Services {
			for _, service := range entry {
				if service.State != "" && !ValidOperation(strings.ToLower(service.State)) {
					return nil, false, errors.New("invalid Docker service state")
				}
				if err := service.Settings.validate(); err != nil {
					return nil, false, err
				}
				env, secrets, err := mergeDockerSettings(dockerConfig.Defaults, service.Settings)
				if err != nil {
					return nil, false, err
				}
				if _, err := expandDockerEnvironment(env, secrets); err != nil {
					return nil, false, err
				}
			}
		}
	} else {
		var config kubernetesServicesConfig
		if err := decodeServicesYAML(out.Bytes(), &config); err != nil {
			return nil, false, err
		}
		if err := validateConfigBackend(config.Backend, "kubernetes"); err != nil {
			return nil, false, err
		}
		if config.Version != 1 {
			return nil, false, errors.New("expected Kubernetes version: 1")
		}
		if err := validateStackEntries(config.Services); err != nil {
			return nil, false, err
		}
		if err := config.Defaults.validate(); err != nil {
			return nil, false, err
		}
		for _, entry := range config.Services {
			for _, service := range entry {
				state := strings.ToLower(service.State)
				if state != "" && state != "up" && state != "down" {
					return nil, false, errors.New("invalid Kubernetes service state")
				}
				if err := service.Settings.validate(); err != nil {
					return nil, false, err
				}
			}
		}
	}
	if !changed {
		return data, false, nil
	}
	return out.Bytes(), true, nil
}

// MigrateServicesConfig is offline: no Docker, converter, cluster or receipt
// access. Every changed source gets a private, non-clobbering backup.
func MigrateServicesConfig(filename string) (string, error) {
	return migrateServicesConfig(filename, flattenServicesYAML)
}

func migrateServicesConfig(filename string, transform func([]byte) ([]byte, bool, error)) (string, error) {
	if filename == "" {
		return "", errors.New("config migrate requires explicit --config")
	}
	info, err := os.Lstat(filename)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("services source must be a regular file, not a symlink")
	}
	original, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}
	converted, changed, err := transform(original)
	if err != nil || !changed {
		return "", err
	}
	backup, err := os.CreateTemp(filepath.Dir(filename), filepath.Base(filename)+".pre-flat-*")
	if err != nil {
		return "", err
	}
	if _, err = backup.Write(original); err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err != nil {
		return backup.Name(), err
	}
	if closeErr != nil {
		return backup.Name(), closeErr
	}
	temp, err := os.CreateTemp(filepath.Dir(filename), ".services-migrate-*")
	if err != nil {
		return backup.Name(), err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(converted); err == nil {
		err = temp.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = temp.Sync()
	}
	closeErr = temp.Close()
	if err != nil {
		return backup.Name(), err
	}
	if closeErr != nil {
		return backup.Name(), closeErr
	}
	current, err := os.Lstat(filename)
	if err != nil {
		return backup.Name(), err
	}
	currentData, err := os.ReadFile(filename)
	if err != nil {
		return backup.Name(), err
	}
	if !os.SameFile(info, current) || !bytes.Equal(original, currentData) {
		return backup.Name(), errors.New("services source changed during migration; preserve backup and retry")
	}
	return backup.Name(), os.Rename(temp.Name(), filename)
}
