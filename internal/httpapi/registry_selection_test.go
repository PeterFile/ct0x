package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

func TestRESTRegistryRestoresProviderSelection(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "empty-codex-home"))
	install := func(dir, version string) domain.ProviderBinary {
		t.Helper()
		pkg := filepath.Join(root, dir, "node_modules", "@openai", "codex")
		if err := os.MkdirAll(pkg, 0700); err != nil {
			t.Fatal(err)
		}
		manifest := fmt.Sprintf(`{"name":"@openai/codex","version":%q,"bin":"codex"}`, version)
		if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(pkg, "codex")
		if err := os.WriteFile(path, []byte("#!/bin/sh\nIFS= read -r request\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return domain.ProviderBinary{Path: path, Version: version}
	}
	fallback := install("default", "0.173.0")
	chosen := install("chosen", "0.172.0")
	t.Setenv("PATH", filepath.Dir(chosen.Path))
	marker := filepath.Join(root, "third-party-started")
	thirdParty := filepath.Join(root, "claude")
	if err := os.WriteFile(thirdParty, []byte(fmt.Sprintf("#!/bin/sh\n: > %q\n", marker)), 0700); err != nil {
		t.Fatal(err)
	}
	descriptor := provider.AdapterDescriptor{ID: "claude", Path: thirdParty, Transport: provider.TransportACP, Timeout: time.Second}
	newBase := func() *provider.Provider {
		return provider.New(map[string]string{"pi": filepath.Join(root, "missing-pi"), "codex": fallback.Path}, filepath.Join(root, "runtime"))
	}
	open := func(p interface {
		domain.Provider
		Close() error
	}) (*http.Server, func()) {
		t.Helper()
		db, err := store.Open(filepath.Join(root, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		s, err := platform.New(platform.Config{DataDir: filepath.Join(root, "data")}, db, p)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		closeService := sync.OnceFunc(func() {
			if err := errors.Join(s.Close(), p.Close(), db.Close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(closeService)
		if err := s.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return serverFor(t, s, DefaultAddress), closeService
	}
	selectBinary := func(server *http.Server, id string, choice domain.ProviderBinary, key string, want int) {
		t.Helper()
		body, err := json.Marshal(choice)
		if err != nil {
			t.Fatal(err)
		}
		w := callHTTP(t, server, http.MethodPost, "/api/v1/providers/"+id+"/selection", string(body), http.Header{"Idempotency-Key": {key}})
		if w.Code != want {
			t.Errorf("select %s returned %d, want %d: %s", id, w.Code, want, w.Body)
		} else if w.Code == http.StatusOK {
			var got domain.ProviderBinary
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got != choice {
				t.Errorf("selection receipt = %+v, %v, want %+v", got, err, choice)
			}
		}
	}
	get := func(server *http.Server, path string, out any) {
		t.Helper()
		w := callHTTP(t, server, http.MethodGet, path, "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus := func(server *http.Server, want domain.ProviderBinary) {
		t.Helper()
		var statuses []domain.ProviderStatus
		get(server, "/api/v1/providers", &statuses)
		for _, status := range statuses {
			if status.ID == "codex" {
				if status.Install != domain.InstallPresent || status.Path != want.Path || strings.TrimPrefix(status.Version, "codex-cli ") != want.Version ||
					status.Transport != "app-server" || status.CheckedAt.IsZero() {
					t.Errorf("Codex status = %+v, want probed installation %+v", status, want)
				}
				return
			}
		}
		t.Error("Codex status is missing")
	}
	server, closeService := open(newBase())
	selectBinary(server, "codex", chosen, "seed", http.StatusOK)
	assertStatus(server, chosen)
	closeService()
	t.Setenv("PATH", filepath.Join(root, "empty-path"))

	registry, err := provider.NewRegistry(newBase(), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	server, closeService = open(registry)
	assertStatus(server, chosen)
	var groups []domain.ProviderInstallations
	get(server, "/api/v1/providers/candidates", &groups)
	if !slices.ContainsFunc(groups, func(group domain.ProviderInstallations) bool {
		return group.ID == "codex" && group.Choice != nil && *group.Choice == chosen && len(group.Candidates) > 0 && group.Candidates[0].ProviderBinary == chosen
	}) {
		t.Errorf("no selected Codex candidate %+v in %+v", chosen, groups)
	}
	selectBinary(server, "claude", domain.ProviderBinary{Path: thirdParty}, "generic", http.StatusBadRequest)
	selectBinary(server, "codex", domain.ProviderBinary{}, "reset", http.StatusOK)
	assertStatus(server, fallback)
	closeService()

	plain := struct{ domain.Provider }{newBase()}
	registry, err = provider.NewRegistry(plain, descriptor)
	if err != nil {
		t.Fatal(err)
	}
	server, _ = open(registry)
	assertStatus(server, fallback)
	get(server, "/api/v1/providers/candidates", &groups)
	if groups == nil || len(groups) != 0 {
		t.Errorf("ordinary base exposed provider installations: %+v", groups)
	}
	selectBinary(server, "codex", fallback, "plain-base", http.StatusServiceUnavailable)
	w := callHTTP(t, server, http.MethodPost, "/api/v1/providers/pi/connection", piFixtureChoice, http.Header{"Idempotency-Key": {"plain-pi"}})
	if w.Code != http.StatusOK {
		t.Fatalf("connect Pi with ordinary base returned %d: %s", w.Code, w.Body)
	}
	var statuses []domain.ProviderStatus
	get(server, "/api/v1/providers", &statuses)
	wantModel := domain.PiModel{Provider: piFixtureVendor, Model: piFixtureModel}
	if !slices.ContainsFunc(statuses, func(status domain.ProviderStatus) bool {
		return status.ID == "pi" && status.PiModel == wantModel && status.CheckedAt.IsZero() &&
			status.Account == domain.AccountUnknown && status.Connectivity == domain.ConnectivityUnchecked && status.ConnectivityEvidence == nil
	}) {
		t.Errorf("ordinary base did not report the saved Pi model as unchecked: %+v", statuses)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("generic descriptor was executed during installation selection: %v", err)
	}
}
