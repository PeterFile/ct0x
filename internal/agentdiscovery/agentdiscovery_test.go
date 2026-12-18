package agentdiscovery

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogIsUnique(t *testing.T) {
	ids, bins := map[string]bool{}, map[string]bool{}
	for _, agent := range Catalog() {
		if agent.ID == "" || agent.Name == "" || agent.Bin == "" {
			t.Fatalf("incomplete %+v", agent)
		}
		if ids[agent.ID] {
			t.Fatalf("duplicate id %s", agent.ID)
		}
		ids[agent.ID] = true
		bins[agent.Bin] = true
		for _, field := range []string{agent.ID, agent.Name, agent.Bin, agent.Website, agent.Description} {
			if strings.Contains(strings.ToLower(field), "magpie") {
				t.Fatalf("%s contains upstream identifier %q", agent.ID, field)
			}
		}
		if agent.Website != "" {
			parsed, err := url.Parse(agent.Website)
			if err != nil || parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.Host == "" {
				t.Fatalf("%s has bad link %q", agent.ID, agent.Website)
			}
			if strings.Contains(strings.ToLower(parsed.Path), "/invite/") {
				t.Fatalf("%s has invite link %q", agent.ID, agent.Website)
			}
			for key := range parsed.Query() {
				lower := strings.ToLower(key)
				if lower == "aff" || lower == "ref" || strings.HasPrefix(lower, "utm_") {
					t.Fatalf("%s has tracking query param %q in %q", agent.ID, key, agent.Website)
				}
			}
		}
	}
	for _, id := range []string{"claude", "codex", "gemini", "cursor", "cline", "pi", "opencode"} {
		if !ids[id] {
			t.Fatalf("missing %s", id)
		}
	}
}

func TestDiscoverListsInstalledFirstWithoutRunningAnything(t *testing.T) {
	found := map[string]string{"gemini": "/bin/gemini", "cline": "/bin/cline"}
	got := Discover(func(bin string) (string, bool) {
		path, ok := found[bin]
		return path, ok
	})
	if len(got) != len(Catalog()) {
		t.Fatalf("got %d of %d", len(got), len(Catalog()))
	}
	if !got[0].Installed || !got[1].Installed || got[2].Installed {
		t.Fatalf("installed agents are not first: %+v", got[:3])
	}
	for _, item := range got[2:] {
		if item.Installed || item.Path != "" {
			t.Fatalf("unexpected %+v", item)
		}
	}
}

func TestSystemFinderUsesExtraDirs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(dir, "agentdiscovery-fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	find := SystemFinder(dir)
	if got, ok := find("agentdiscovery-fake"); !ok || got != path {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := find("agentdiscovery-missing"); ok {
		t.Fatal("found a missing binary")
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := find("plain"); ok {
		t.Fatal("non-executable file was accepted")
	}
}
