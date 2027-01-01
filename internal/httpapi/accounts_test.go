package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func accountServer(t *testing.T, dir string) (*http.Server, func()) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	adapter := testBuiltinRegistry(t, nil, filepath.Join(dir, "providers"))
	service, err := platform.New(platform.Config{DataDir: dir}, db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	closeServer := sync.OnceFunc(func() {
		if err := errors.Join(service.Close(), adapter.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeServer)
	return serverFor(t, service, DefaultAddress), closeServer
}

func TestRESTProviderAccounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "工作区 'one'")
	server, closeServer := accountServer(t, dir)
	const path = "/api/v1/me/accounts"
	call := func(method string, id domain.ID, body, key string, want int) []byte {
		t.Helper()
		target := path
		if id != "" {
			target += "/" + string(id)
		}
		headers := make(http.Header)
		if key != "" {
			headers.Set("Idempotency-Key", key)
		}
		w := callHTTP(t, server, method, target, body, headers)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, target, w.Code, want, w.Body)
		}
		if strings.Contains(w.Body.String(), "fixture-private-value") {
			t.Fatal("credentials exposed")
		}
		return w.Body.Bytes()
	}
	list := func() []domain.ProviderAccountStatus {
		t.Helper()
		var items []domain.ProviderAccountStatus
		if err := json.Unmarshal(call("GET", "", "", "", 200), &items); err != nil {
			t.Fatal(err)
		}
		return items
	}
	if items := list(); items == nil || len(items) != 0 {
		t.Fatalf("new registry = %+v", items)
	}
	for _, body := range []string{
		`{"provider_id":"other","label":"test"}`, `{"provider_id":"pi","label":" "}`,
		`{"provider_id":"pi","label":"test","path":"/tmp"}`,
		`{"provider_id":"codex","label":"test","token":"fixture-private-value"}`,
	} {
		call("POST", "", body, "invalid", 400)
	}
	for _, headers := range []http.Header{{"Authorization": {"Bearer member-key"}}, {"Origin": {"https://elsewhere.example"}}, {"Sec-Fetch-Site": {"cross-site"}}} {
		if w := callHTTP(t, server, "GET", path, "", headers); w.Code != 403 {
			t.Errorf("account metadata accessible: %d", w.Code)
		}
	}
	const first = `{"provider_id":"codex","label":"  Work  "}`
	call("POST", "", first, "a", 201)
	call("POST", "", first, "a", 201)
	call("POST", "", `{"provider_id":"codex","label":"work"}`, "duplicate", 409)
	call("POST", "", `{"provider_id":"codex","label":"备用"}`, "b", 201)
	call("POST", "", `{"provider_id":"pi","label":"Work"}`, "c", 201)
	call("POST", "", `{"provider_id":"claude","label":"Work"}`, "d", 201)
	items := list()
	if len(items) != 4 {
		t.Fatalf("accounts: %+v", items)
	}
	for _, item := range items {
		marker := map[string]string{"codex": "CODEX_HOME=", "pi": "PI_CODING_AGENT_DIR=", "claude": "CLAUDE_CONFIG_DIR="}[item.ProviderID]
		home := domain.AccountHome(dir, item.ID)
		info, err := os.Lstat(home)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || item.AuthPresent || item.Default ||
			!strings.Contains(item.LoginCommand, marker) || !strings.Contains(item.LoginCommand, string(item.ID)) || !strings.Contains(item.LoginCommand, `'\''`) {
			t.Fatalf("profile %v: %v", item, err)
		}
	}
	a, b := items[1], items[2]
	if a.ProviderID != "codex" || a.Label != "Work" || a.Priority != 1 || b.Priority != 2 || a.ID == b.ID {
		t.Fatalf("order: %+v", items)
	}
	call("PATCH", a.ID, `{"revision":1,"default":true}`, "no-auth", 412)
	credential := filepath.Join(domain.AccountHome(dir, a.ID), "auth.json")
	if err := os.WriteFile(credential, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-private-value"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(credential, filepath.Join(domain.AccountHome(dir, b.ID), "auth.json")); err != nil {
		t.Fatal(err)
	}
	call("PATCH", a.ID, `{"revision":1,"reauth":true,"default":true,"label":"主账号"}`, "login", 200)
	call("PATCH", a.ID, `{"revision":1,"paused":true}`, "stale", 412)
	call("PATCH", b.ID, `{"revision":1,"priority":3}`, "bounds", 400)
	link := filepath.Join(domain.AccountHome(dir, b.ID), "auth.json")
	if list()[2].AuthPresent {
		t.Fatal("accepted another account's credential symlink")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-private-value"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	call("PATCH", b.ID, `{"revision":1,"priority":1,"default":true}`, "switch", 200)
	closeServer()
	server, _ = accountServer(t, dir)
	items = list()
	if items[1].ID != b.ID || !items[1].AuthPresent || !items[1].Default || items[1].Revision != 2 ||
		items[2].ID != a.ID || items[2].Label != "主账号" || !items[2].AuthPresent || items[2].Default || items[2].AuthRevision != 2 || items[2].Revision != 3 {
		t.Fatalf("restored accounts: %+v", items)
	}
	call("PATCH", b.ID, `{"revision":2,"default":false}`, "restore", 200)
	if list()[1].Default {
		t.Fatal("host default not restored")
	}
	call("PATCH", b.ID, `{"revision":3,"paused":true}`, "pause", 200)
	call("PATCH", b.ID, `{"revision":4,"default":true}`, "paused-default", 400)
	call("DELETE", b.ID, `{"revision":1}`, "stale-delete", 412)
	call("DELETE", b.ID, `{"revision":4}`, "remove", 200)
	items = list()
	if len(items) != 3 || items[1].ID != a.ID || items[1].Priority != 1 {
		t.Fatalf("remaining: %+v", items)
	}
	call("DELETE", a.ID, `{"revision":4}`, "remove2", 200)
	if data, err := os.ReadFile(credential); err != nil || !strings.Contains(string(data), "fixture-private-value") {
		t.Fatal("removed external credential")
	}
}

func TestAccountHomeRejectsLink(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	server, _ := accountServer(t, dir)
	if err := os.Symlink(other, filepath.Join(dir, "accounts")); err != nil {
		t.Fatal(err)
	}
	w := callHTTP(t, server, "POST", "/api/v1/me/accounts", `{"label":"工作","provider_id":"codex"}`, http.Header{"Idempotency-Key": {"create"}})
	if w.Code != 503 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatalf("wrote through symlink: %v, %v", entries, err)
	}
	w = callHTTP(t, server, "GET", "/api/v1/me/accounts", "", nil)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("transaction not rolled back: %s", w.Body)
	}
}

func TestLocalAccountManagementRoutes(t *testing.T) {
	server, _ := accountServer(t, t.TempDir())
	const budgets = "/api/v1/me/budgets"
	const profiles = "/api/v1/agent-profiles"
	const members = "/api/v1/projects/p/channels/c/members"
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/me/usage"},
		{"GET", "/api/v1/me/usage?summary=agent&timezone=UTC"},
		{"GET", budgets},
		{"GET", budgets + "/targets?scope=project"},
		{"PUT", budgets},
		{"POST", budgets + "/settle"},
		{"GET", inspectionGrantsPath},
		{"POST", inspectionGrantsPath},
		{"DELETE", inspectionGrantsPath + "/grant"},
		{"POST", inspectionGrantsPath + "/grant/inspect"},
		{"GET", "/api/v1/me/look-around/inspections"},
		{"GET", "/api/v1/me/suggestions"},
		{"POST", "/api/v1/me/suggestions/suggestion/actions"},
		{"GET", "/api/v1/bots"},
		{"POST", "/api/v1/bots"},
		{"PUT", "/api/v1/bots/bot"},
		{"GET", profiles},
		{"POST", profiles},
		{"PUT", profiles + "/profile"},
		{"DELETE", profiles + "/profile"},
		{"GET", members},
		{"POST", members},
		{"PATCH", members + "/member"},
		{"DELETE", members + "/member"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			for _, headers := range []http.Header{
				{"Authorization": {"Bearer member-key"}},
				{"Sec-Fetch-Site": {"cross-site"}},
				{"Origin": {"https://elsewhere.example"}},
			} {
				w := callHTTP(t, server, route.method, route.path, "", headers)
				if w.Code != http.StatusForbidden {
					t.Errorf("expected forbidden, got %d", w.Code)
				}
			}
			w := callHTTP(t, server, route.method, route.path, "", nil)
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("cache control = %q", w.Header().Get("Cache-Control"))
			}
			if route.method == "GET" && route.path != members && w.Code != http.StatusOK {
				t.Errorf("local read = %d, %s", w.Code, w.Body.String())
			}
		})
	}
}
