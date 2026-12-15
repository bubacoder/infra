package storageinventory

import "testing"

func TestValidateInventory(t *testing.T) {
	valid := Inventory{
		Version:       1,
		Server:        "192.0.2.10",
		Clients:       []string{"192.0.2.20"},
		DataRoots:     []string{"/srv/media"},
		BackingMounts: []string{"/srv"},
		Exports: map[string]Export{
			"books": {Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-only", Capacity: "1Gi"},
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		edit func(*Inventory)
	}{
		{"empty server", func(i *Inventory) { i.Server = "" }},
		{"invalid client", func(i *Inventory) { i.Clients = []string{"*"} }},
		{"root filesystem", func(i *Inventory) { i.DataRoots = []string{"/"} }},
		{"missing backing mount", func(i *Inventory) { i.BackingMounts = nil }},
		{"export outside backing mount", func(i *Inventory) { i.BackingMounts = []string{"/elsewhere"} }},
		{"unclean path", func(i *Inventory) {
			i.Exports["books"] = Export{Source: "/srv/media/../books", ServerPath: "/srv/books", Access: "read-only", Capacity: "1Gi"}
		}},
		{"source outside roots", func(i *Inventory) {
			i.Exports["books"] = Export{Source: "/srv/other", ServerPath: "/srv/books", Access: "read-only", Capacity: "1Gi"}
		}},
		{"invalid mode", func(i *Inventory) {
			i.Exports["books"] = Export{Source: "/srv/media/books", ServerPath: "/srv/books", Access: "write", Capacity: "1Gi"}
		}},
		{"zero capacity", func(i *Inventory) {
			i.Exports["books"] = Export{Source: "/srv/media/books", ServerPath: "/srv/books", Access: "read-write", Capacity: "0"}
		}},
		{"duplicate source", func(i *Inventory) {
			i.Exports["other"] = i.Exports["books"]
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			copy := valid
			copy.Exports = map[string]Export{"books": valid.Exports["books"]}
			test.edit(&copy)
			if err := copy.Validate(); err == nil {
				t.Fatal("expected invalid inventory")
			}
		})
	}
}

func TestMatchDataRootUsesPathBoundaries(t *testing.T) {
	i := Inventory{DataRoots: []string{"/srv/media"}}
	if !i.Contains("/srv/media/books") || i.Contains("/srv/mediated") {
		t.Fatal("data roots must match complete path components")
	}
}
