package agentdiscovery

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

type Known struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Bin         string `json:"-"`
	Website     string `json:"website,omitempty"`
	Description string `json:"description,omitempty"`
}

type Discovered struct {
	Known
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
}

type Finder func(bin string) (string, bool)

func Catalog() []Known {
	return slices.Clone(known)
}

func Discover(find Finder) []Discovered {
	out := make([]Discovered, 0, len(known))
	for _, agent := range known {
		path, ok := find(agent.Bin)
		item := Discovered{Known: agent, Installed: ok}
		if ok {
			item.Path = path
		}
		out = append(out, item)
	}
	slices.SortStableFunc(out, func(a, b Discovered) int {
		switch {
		case a.Installed == b.Installed:
			return 0
		case a.Installed:
			return -1
		default:
			return 1
		}
	})
	return out
}

func SystemFinder(extraDirs ...string) Finder {
	return func(bin string) (string, bool) {
		if path, err := exec.LookPath(bin); err == nil {
			return path, true
		}
		for _, dir := range extraDirs {
			path := filepath.Join(dir, bin)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				return path, true
			}
		}
		return "", false
	}
}

func UserDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, "go", "bin"),
		filepath.Join(home, ".npm-global", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	}
}
