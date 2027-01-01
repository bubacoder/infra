package conversion

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter/internal/projectinput"
	"github.com/compose-spec/compose-go/v2/types"
)

// autoBindClaims only classifies binds under explicitly selected roots.
// Other absolute binds must be explicitly mapped or supplied by NFS.
func autoBindClaims(project *types.Project, storage StorageOptions, nfs map[string]string) (StorageOptions, error) {
	if len(storage.AutoBindRoots) == 0 {
		return storage, nil
	}
	storage.BindClaims = maps.Clone(storage.BindClaims)
	if storage.BindClaims == nil {
		storage.BindClaims = map[string]string{}
	}
	for _, service := range project.Services {
		for _, volume := range service.Volumes {
			if volume.Type != "bind" || !filepath.IsAbs(volume.Source) {
				continue
			}
			if filepath.Clean(volume.Source) != volume.Source || volume.Source == "/" {
				return storage, fmt.Errorf("automatic bind classification requires clean absolute paths")
			}
			if slices.Contains(storage.HostPaths, volume.Source) {
				if _, ok := nfs[volume.Source]; ok {
					return storage, fmt.Errorf("hostPaths cannot overlap an NFS export")
				}
				continue
			}
			if _, ok := nfs[volume.Source]; ok {
				continue
			}
			if _, ok := storage.BindClaims[volume.Source]; ok {
				continue
			}
			matched := false
			for _, root := range storage.AutoBindRoots {
				if strings.HasPrefix(volume.Source, root+"/") {
					matched = true
					break
				}
			}
			if !matched {
				return storage, fmt.Errorf("absolute bind is not covered by an approved storage root, NFS export or explicit claim")
			}
			hash := sha256.Sum256([]byte(volume.Source))
			storage.BindClaims[volume.Source] = fmt.Sprintf("data-%x", hash[:8])
		}
	}
	return storage, nil
}

func planBindClaims(project *types.Project, explicit, nfs map[string]string, input *projectinput.Metadata) (map[string]string, error) {
	result := make(map[string]string, len(explicit)+len(nfs))
	claimSources := map[string]string{}
	for source, claim := range nfs {
		result[source] = claim
		claimSources[claim] = source
	}
	for source, claim := range explicit {
		if _, exists := result[source]; exists {
			return nil, fmt.Errorf("bindClaims cannot overlap an NFS export")
		}
		if _, exists := claimSources[claim]; exists {
			return nil, fmt.Errorf("bindClaims cannot reuse an NFS claim")
		}
		result[source] = claim
		claimSources[claim] = source
	}
	used := map[string]bool{}
	for _, service := range project.Services {
		for _, volume := range service.Volumes {
			if volume.Type == "volume" {
				claim := volume.Source
				if input != nil {
					if mapped, ok := input.Claims[claim]; ok {
						claim = mapped
					}
				}
				if _, exists := claimSources[claim]; exists {
					return nil, fmt.Errorf("bindClaims cannot reuse a named volume claim")
				}
			}
			if volume.Type != "bind" {
				continue
			}
			if _, exists := explicit[volume.Source]; !exists {
				continue
			}
			if volume.Bind != nil && volume.Bind.Propagation != "" && volume.Bind.Propagation != "private" && volume.Bind.Propagation != "rprivate" {
				return nil, fmt.Errorf("PVC-mapped bind does not support mount propagation")
			}
			used[volume.Source] = true
		}
	}
	for source := range explicit {
		if !used[source] {
			return nil, fmt.Errorf("bindClaims contains an unused source")
		}
	}
	return result, nil
}

func planOwnershipInits(project *types.Project, storage StorageOptions, selected map[string]bool) (map[string]OwnershipInit, error) {
	result := map[string]OwnershipInit{}
	for _, init := range storage.OwnershipInits {
		service, exists := project.Services[init.Service]
		if !exists || selected[init.Service] || service.User != fmt.Sprintf("%d:%d", init.UID, init.GID) {
			return nil, fmt.Errorf("ownership initializer requires a normal service with matching numeric user and group")
		}
		count := 0
		for name, candidate := range project.Services {
			for _, volume := range candidate.Volumes {
				if volume.Type == "bind" && volume.Source == init.Source {
					if name != init.Service || volume.ReadOnly {
						return nil, fmt.Errorf("ownership initializer requires an exclusive writable bind")
					}
					count++
				}
			}
		}
		if count != 1 {
			return nil, fmt.Errorf("ownership initializer requires exactly one matching bind")
		}
		result[init.Service] = init
	}
	return result, nil
}
