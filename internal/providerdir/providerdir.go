package providerdir

import (
	"slices"
	"strings"
)

type Kind string

const (
	KindVendor Kind = "vendor"
	KindRelay  Kind = "relay"
	KindLocal  Kind = "local"
)

type Entry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    Kind   `json:"kind"`
	Website string `json:"website,omitempty"`
	KeysURL string `json:"keys_url,omitempty"`
	Note    string `json:"note,omitempty"`
	NoKey   bool   `json:"no_key,omitempty"`
}

func Presets() []Entry {
	return slices.Clone(presets)
}

func Search(query string) []Entry {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return Presets()
	}
	var out []Entry
	for _, entry := range presets {
		if strings.Contains(strings.ToLower(entry.Name+" "+entry.ID+" "+entry.Note), query) {
			out = append(out, entry)
		}
	}
	return out
}
