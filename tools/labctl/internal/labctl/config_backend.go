package labctl

import (
	"bytes"
	"errors"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

func validateConfigBackend(declared, expected string) error {
	if declared != "" && declared != "compose" && declared != "kubernetes" {
		return errors.New("services backend must be compose or kubernetes")
	}
	if declared != "" && expected != "" && declared != expected {
		return errors.New("services backend conflicts with selected backend")
	}
	return nil
}

// ConfigBackend reads only the manifest, never referenced files or live state.
// requested is empty unless the operator explicitly supplied --backend.
// Legacy manifests without a backend retain the selected backend or Compose.
func ConfigBackend(filename, requested string) (string, error) {
	if err := validateConfigBackend(requested, ""); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return "", errors.New("cannot read services configuration")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if decoder.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return "", errors.New("invalid services YAML")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return "", errors.New("services configuration requires one YAML document")
	}
	// Decode privately to reject duplicate keys without exposing parser values.
	var value any
	if doc.Decode(&value) != nil {
		return "", errors.New("invalid or duplicate services YAML fields")
	}
	declared := ""
	root := doc.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Tag == "!!merge" {
			return "", errors.New("root YAML merge keys are not supported in services configuration")
		}
		if root.Content[i].Value == "backend" {
			node := root.Content[i+1]
			if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Value == "" {
				return "", errors.New("services backend must be compose or kubernetes")
			}
			declared = node.Value
		}
	}
	if err := validateConfigBackend(declared, requested); err != nil {
		return "", err
	}
	if declared != "" {
		return declared, nil
	}
	if requested != "" {
		return requested, nil
	}
	return "compose", nil
}
