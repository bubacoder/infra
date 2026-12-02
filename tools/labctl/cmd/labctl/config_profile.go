package main

import (
	"errors"
	"flag"
	"path/filepath"
	"regexp"
)

var profileName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type configSelector struct {
	file    string
	profile string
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
	directory := "docker"
	if backend == "kubernetes" {
		directory = "kubernetes"
	}
	return filepath.Join(root, "config", directory, s.profile, "services.yaml"), nil
}
