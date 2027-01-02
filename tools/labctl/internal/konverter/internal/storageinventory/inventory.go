// Package storageinventory validates an explicit snapshot of NFS configuration.
// It does not access the filesystem, network or cluster.
package storageinventory

import (
	"fmt"
	"net"
	"path"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
)

var inventoryPathPattern = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
var inventoryCapacityPattern = regexp.MustCompile(`^[1-9][0-9]*(Ki|Mi|Gi|Ti|Pi|Ei)?$`)

// Inventory is shared operator input, not a discovery mechanism.
type Inventory struct {
	Version       int               `yaml:"version"`
	Server        string            `yaml:"server"`
	Clients       []string          `yaml:"clients"`
	DataRoots     []string          `yaml:"dataRoots"`
	BackingMounts []string          `yaml:"backingMounts"`
	Exports       map[string]Export `yaml:"exports"`
}

// Export associates one exact Compose source with an existing NFS export.
type Export struct {
	Source     string `yaml:"source"`
	ServerPath string `yaml:"serverPath"`
	Access     string `yaml:"access"`
	Capacity   string `yaml:"capacity"`
}

func cleanAbsolute(p string) bool {
	return p != "/" && path.Clean(p) == p && inventoryPathPattern.MatchString(p)
}

// Contains reports whether p is at or beneath a configured data root.
func (i Inventory) Contains(p string) bool {
	for _, root := range i.DataRoots {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}

// Validate rejects ambiguous, unsafe or incomplete definitions.
func (i Inventory) Validate() error {
	if i.Version != 1 {
		return fmt.Errorf("storage inventory version must be 1")
	}
	if net.ParseIP(i.Server) == nil && len(validation.IsDNS1123Subdomain(i.Server)) != 0 {
		return fmt.Errorf("storage inventory requires a valid server address")
	}
	if len(i.Clients) == 0 || len(i.DataRoots) == 0 || len(i.BackingMounts) == 0 || len(i.Exports) == 0 {
		return fmt.Errorf("storage inventory requires clients, data roots, backing mounts and exports")
	}
	for _, client := range i.Clients {
		if net.ParseIP(client) != nil {
			continue
		}
		if _, _, err := net.ParseCIDR(client); err != nil {
			return fmt.Errorf("storage inventory clients must be IP addresses or CIDRs")
		}
	}
	roots := map[string]bool{}
	for _, root := range i.DataRoots {
		if !cleanAbsolute(root) || roots[root] {
			return fmt.Errorf("storage inventory data roots must be unique clean absolute paths")
		}
		roots[root] = true
	}
	mounts := map[string]bool{}
	for _, mount := range i.BackingMounts {
		if !cleanAbsolute(mount) || mounts[mount] {
			return fmt.Errorf("storage inventory backing mounts must be unique clean absolute paths")
		}
		mounts[mount] = true
	}
	sources := map[string]bool{}
	serverPaths := map[string]bool{}
	for name, export := range i.Exports {
		if len(validation.IsDNS1123Label(name)) != 0 {
			return fmt.Errorf("storage inventory export name must be a DNS label")
		}
		if !cleanAbsolute(export.Source) || !cleanAbsolute(export.ServerPath) || !i.Contains(export.Source) {
			return fmt.Errorf("storage inventory export paths must be clean absolute paths under a data root")
		}
		covered := false
		for _, mount := range i.BackingMounts {
			if export.ServerPath == mount || strings.HasPrefix(export.ServerPath, mount+"/") {
				covered = true
			}
		}
		if !covered {
			return fmt.Errorf("storage inventory export server paths must be under a backing mount")
		}
		if sources[export.Source] || serverPaths[export.ServerPath] {
			return fmt.Errorf("storage inventory export paths must be unique")
		}
		sources[export.Source] = true
		serverPaths[export.ServerPath] = true
		if export.Access != "read-only" && export.Access != "read-write" {
			return fmt.Errorf("storage inventory access must be read-only or read-write")
		}
		size, err := resource.ParseQuantity(export.Capacity)
		if !inventoryCapacityPattern.MatchString(export.Capacity) || err != nil || size.Sign() <= 0 || size.Cmp(resource.MustParse("9223372036854775807")) > 0 {
			return fmt.Errorf("storage inventory capacity must be a positive bounded Kubernetes quantity")
		}
	}
	return nil
}
