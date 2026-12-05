package main

import (
	"errors"
	"flag"
	"path/filepath"
	"regexp"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

var profileName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type configSelector struct {
	file    string
	profile string
}

// resolveBackend reads the backend from the selected profile.
func (s configSelector) resolveBackend(root, requested string) (string, string, error) {
	if requested != "" && requested != "compose" && requested != "kubernetes" {
		return "", "", errors.New("--backend must be compose or kubernetes")
	}
	filename, err := s.resolve(root, requested)
	if err != nil {
		return "", "", err
	}
	if filename == "" {
		return "", requested, nil
	}
	backend, err := labctl.ConfigBackend(filename, requested)
	return filename, backend, err
}

func (s *configSelector) register(flags *flag.FlagSet, alias bool) {
	setFile := func(value string) error {
		if value == "" {
			return errors.New("config path must not be empty")
		}
		s.file = value
		return nil
	}
	flags.Func("config", "path to services configuration", setFile)
	if alias {
		flags.Func("c", "alias for --config", setFile)
	}
	flags.Func("profile", "configuration profile name", func(value string) error {
		if value == "" {
			return errors.New("profile name must not be empty")
		}
		s.profile = value
		return nil
	})
}

func (s configSelector) resolve(root, backend string) (string, error) {
	if s.file != "" && s.profile != "" {
		return "", errors.New("--config and --profile are mutually exclusive")
	}
	if s.profile == "" {
		return s.file, nil
	}
	if !profileName.MatchString(s.profile) || s.profile == "." || s.profile == ".." {
		return "", errors.New("invalid profile name")
	}
	return filepath.Join(root, "config", "profiles", s.profile, "services.yaml"), nil
}
