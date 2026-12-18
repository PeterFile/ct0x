package providerdir

import (
	"net/url"
	"testing"
)

func TestPresetsAreUniqueAndComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, entry := range Presets() {
		if entry.ID == "" || entry.Name == "" {
			t.Fatalf("incomplete entry %+v", entry)
		}
		if seen[entry.ID] {
			t.Fatalf("duplicate id %q", entry.ID)
		}
		seen[entry.ID] = true
		switch entry.Kind {
		case KindVendor, KindRelay, KindLocal:
		default:
			t.Fatalf("%s has kind %q", entry.ID, entry.Kind)
		}
		for _, link := range []string{entry.Website, entry.KeysURL} {
			if link == "" {
				continue
			}
			parsed, err := url.Parse(link)
			if err != nil || parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.Host == "" {
				t.Fatalf("%s has bad link %q", entry.ID, link)
			}
		}
	}
	for _, id := range []string{"anthropic", "openai", "deepseek", "openrouter", "ollama"} {
		if !seen[id] {
			t.Fatalf("missing %s", id)
		}
	}
}

func TestPresetsReturnsCopy(t *testing.T) {
	first := Presets()
	first[0].Name = "changed"
	if Presets()[0].Name == "changed" {
		t.Fatal("Presets exposed internal slice")
	}
}

func TestSearch(t *testing.T) {
	if got := Search("DEEPSEEK"); len(got) == 0 || got[0].ID != "deepseek" {
		t.Fatalf("got %+v", got)
	}
	if len(Search("")) != len(Presets()) {
		t.Fatal("empty query should list everything")
	}
	if len(Search("no-such-vendor-xyz")) != 0 {
		t.Fatal("unexpected match")
	}
}
