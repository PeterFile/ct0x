package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

type nativeSkillDriver struct {
	provider.AgentDriver
	id, dir string
}

func (d nativeSkillDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{ID: d.id, DisplayName: d.id, Transport: "fixture", NativeSkillDir: d.dir}
}

func (nativeSkillDriver) Close() error { return nil }

func newSkillScanService(t *testing.T, root string, backend domain.Provider) *Service {
	t.Helper()
	db, err := store.Open(filepath.Join(root, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service, err := New(Config{DataDir: filepath.Join(root, "data")}, db, backend)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func writeScannedSkill(t *testing.T, base, name string) {
	t.Helper()
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: 测试技能\n---\n# 测试技能\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSkillCatalogSkipsHomeWithoutDeclarations(t *testing.T) {
	t.Setenv("HOME", filepath.Join(t.TempDir(), "missing"))
	registry := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = registry.Close() })
	if err := registry.Register(nativeSkillDriver{id: "plain"}); err != nil {
		t.Fatal(err)
	}
	service := newSkillScanService(t, t.TempDir(), registry)
	if err := service.scanSkillCatalog(t.Context(), make(skillScanState)); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSkillCatalogUsesRegisteredDriversWithoutProbe(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	writeScannedSkill(t, home, "undeclared")
	writeScannedSkill(t, filepath.Join(home, ".codex", "skills"), "shared")
	writeScannedSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "shared")
	registry, err := provider.NewProductionRegistry(nil, filepath.Join(root, "providers"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	service := newSkillScanService(t, root, registry)
	for _, dir := range []string{".", "../outside", filepath.Join(root, "outside")} {
		if err := registry.Register(nativeSkillDriver{id: "unsafe", dir: dir}); !errors.Is(err, domain.Invalid) {
			t.Fatalf("register %q: %v", dir, err)
		}
	}
	if err := registry.Register(nativeSkillDriver{id: "fifth", dir: "custom/library"}); err != nil {
		t.Fatal(err)
	}
	state := make(skillScanState)
	check := func(wantErr error, wantURIs ...string) {
		t.Helper()
		if err := service.scanSkillCatalog(t.Context(), state); !errors.Is(err, wantErr) {
			t.Fatalf("scan: %v, want %v", err, wantErr)
		}
		page, err := service.Skills(t.Context(), domain.Scope{}, "", domain.PageQuery{})
		if err != nil || len(page.Items) != len(wantURIs) {
			t.Fatalf("catalog = %+v, %v", page, err)
		}
		got := make(map[string]domain.SkillSnapshot)
		for _, item := range page.Items {
			got[item.SourceURI] = item
		}
		for _, uri := range wantURIs {
			if item := got[uri]; item.Source != domain.NativeSkill || item.SourceMissing || !item.Conflict {
				t.Errorf("native source %s = %+v", uri, item)
			}
		}
	}
	const first, second, fifth = "codex/shared/SKILL.md", "pi/shared/SKILL.md", "fifth/shared/SKILL.md"
	check(nil, first, second)
	writeScannedSkill(t, filepath.Join(home, "custom", "library"), "shared")
	check(nil, first, second, fifth)
	writeScannedSkill(t, filepath.Join(root, "outside", "library"), "secret")
	if err := os.Symlink("../outside", filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(nativeSkillDriver{id: "escape", dir: "escape/library"}); err != nil {
		t.Fatal(err)
	}
	check(domain.Invalid, first, second, fifth)
}

type providerWithoutCatalog struct{ domain.Provider }

func TestNativeSkillCatalogRetiresRevokedSourcesOnRestart(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	writeScannedSkill(t, filepath.Join(home, "custom"), "manual")
	newRegistry := func(drivers ...nativeSkillDriver) *provider.DriverRegistry {
		t.Helper()
		registry := provider.NewDriverRegistry()
		t.Cleanup(func() { _ = registry.Close() })
		for _, driver := range drivers {
			if err := registry.Register(driver); err != nil {
				t.Fatal(err)
			}
		}
		return registry
	}
	enabled := newRegistry(nativeSkillDriver{id: "fifth", dir: "custom"})
	var original domain.SkillSnapshot
	for _, test := range []struct {
		name    string
		backend domain.Provider
		home    string
		missing bool
	}{
		{"declared", enabled, home, false},
		{"catalog unavailable", providerWithoutCatalog{enabled}, home, false},
		{"home unavailable", enabled, "", false},
		{"declaration withdrawn", newRegistry(nativeSkillDriver{id: "fifth"}), home, true},
		{"declaration restored", enabled, home, false},
		{"driver removed", newRegistry(), home, true},
		{"driver restored", enabled, home, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", test.home)
			service := newSkillScanService(t, root, test.backend)
			if err := service.scanSkillCatalog(t.Context(), make(skillScanState)); err != nil {
				t.Fatal(err)
			}
			page, err := service.Skills(t.Context(), domain.Scope{}, "", domain.PageQuery{})
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("catalog = %+v, %v", page, err)
			}
			item := page.Items[0]
			if original.ID == "" {
				original = item
			}
			if item.SourceMissing != test.missing || item.ID != original.ID || item.Content == "" || item.Content != original.Content {
				t.Fatalf("snapshot after restart = %+v, want original with missing=%v", item, test.missing)
			}
		})
	}
}
