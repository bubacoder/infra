package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"

	"github.com/bubacoder/infra/tools/labctl/internal/labctl"
)

var profileName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type configSelector struct {
	file    string
	profile string
}

// resolveBackend discovers a unique profile across both backend directories.
// An explicit backend can disambiguate profile names, but cannot override the
// backend declared by the selected file.
func (s configSelector) resolveBackend(root, requested string) (string, string, error) {
	if requested != "" && requested != "compose" && requested != "kubernetes" {
		return "", "", errors.New("--backend must be compose or kubernetes")
	}
	filename, err := s.resolve(root, requested)
	if err != nil {
		return "", "", err
	}
	if s.profile != "" && requested == "" {
		compose, _ := s.resolve(root, "compose")
		kube, _ := s.resolve(root, "kubernetes")
		exists := func(path string) (bool, error) {
			_, err := os.Stat(path)
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return err == nil, err
		}
		dockerExists, err := exists(compose)
		if err != nil {
			return "", "", errors.New("cannot inspect Compose profile")
		}
		kubeExists, err := exists(kube)
		if err != nil {
			return "", "", errors.New("cannot inspect Kubernetes profile")
		}
		if dockerExists && kubeExists {
			return "", "", errors.New("profile exists for both backends; use --config or explicit --backend")
		}
		if kubeExists {
			filename = kube
		}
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
	directory := "docker"
	if backend == "kubernetes" {
		directory = "kubernetes"
	}
	return filepath.Join(root, "config", directory, s.profile, "services.yaml"), nil
}
