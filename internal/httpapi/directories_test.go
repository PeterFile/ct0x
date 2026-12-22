package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

const directoryEndpoint = "/api/v1/fs/directories"

type directoryListing struct {
	NodeID     string `json:"node_id"`
	Path       string `json:"path"`
	ParentPath string `json:"parent_path"`
	Selectable bool   `json:"selectable"`
	Items      []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"items"`
	Truncated bool `json:"truncated"`
}

func makeDirectory(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func directoryFixture(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp("/tmp", "aw-directories-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(path) })
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func directoryURL(path string) string {
	return directoryEndpoint + "?path=" + url.QueryEscape(path)
}

func listing(t *testing.T, response *httptest.ResponseRecorder) directoryListing {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", response.Code, response.Body)
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("directory listing can be cached")
	}
	var result directoryListing
	decoder := json.NewDecoder(response.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDirectoryBrowserListsOnlyCanonicalDirectories(t *testing.T) {
	base := directoryFixture(t)
	home := makeDirectory(t, filepath.Join(base, "home"))
	t.Setenv("HOME", home)
	parent := makeDirectory(t, filepath.Join(home, "项目"))
	private := makeDirectory(t, filepath.Join(parent, ".local"))
	other := makeDirectory(t, filepath.Join(parent, "目录 + #? "))
	empty := makeDirectory(t, filepath.Join(parent, "Alpha"))
	makeDirectory(t, filepath.Join(parent, ".ssh", "sensitive"))
	if err := os.WriteFile(filepath.Join(parent, "private-file"), []byte("private-file-contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, filepath.Join(parent, "link-to-private")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(empty, filepath.Join(parent, "link-to-public")); err != nil {
		t.Fatal(err)
	}
	server := serverFor(t, nil, DefaultAddress)
	t.Run("home is a navigation starting point", func(t *testing.T) {
		got := listing(t, callHTTP(t, server, "GET", directoryEndpoint, "", nil))
		if got.NodeID != "fixture-node" || got.Path != home || got.ParentPath != "" || got.Selectable || len(got.Items) != 1 || got.Items[0].Path != parent {
			t.Fatal("home should list its directories without allowing home selection")
		}
	})
	t.Run("only named visible directories", func(t *testing.T) {
		got := listing(t, callHTTP(t, server, "GET", directoryURL(parent), "", nil))
		if got.NodeID != "fixture-node" || got.Path != parent || got.ParentPath != home || !got.Selectable || got.Truncated {
			t.Fatal("a project directory must be browseable and selectable")
		}
		var names, paths []string
		for _, entry := range got.Items {
			names = append(names, entry.Name)
			paths = append(paths, entry.Path)
		}
		if !reflect.DeepEqual(names, []string{"Alpha", "目录 + #? "}) || !reflect.DeepEqual(paths, []string{empty, other}) {
			t.Fatalf("unexpected directory names: %q", names)
		}
	})
	t.Run("exact empty directory is selectable", func(t *testing.T) {
		got := listing(t, callHTTP(t, server, "GET", directoryURL(other), "", nil))
		if !got.Selectable || got.ParentPath != parent || got.Path != other || got.Items == nil || len(got.Items) != 0 || got.Truncated {
			t.Fatal("empty directory should be selectable and have an empty array")
		}
	})
	for _, tc := range []struct {
		name   string
		target string
		status int
		code   string
	}{
		{"root", directoryURL("/"), 403, "forbidden"},
		{"system subtree", directoryURL("/etc/ssl"), 403, "forbidden"},
		{"system case variant", directoryURL("/SYSTEM/Library"), 403, "forbidden"},
		{"other user home", directoryURL("/Users/another-user"), 403, "forbidden"},
		{"hidden runtime data", directoryURL(private), 403, "forbidden"},
		{"hidden runtime descendant", directoryURL(filepath.Join(private, "child")), 403, "forbidden"},
		{"hidden location", directoryURL(filepath.Join(parent, ".ssh", "sensitive")), 403, "forbidden"},
		{"file", directoryURL(filepath.Join(parent, "private-file")), 404, "not_found"},
		{"symlink to private directory", directoryURL(filepath.Join(parent, "link-to-private")), 404, "not_found"},
		{"symlink ancestor", directoryURL(filepath.Join(parent, "link-to-private", "child")), 404, "not_found"},
		{"symlink to allowed directory", directoryURL(filepath.Join(parent, "link-to-public")), 404, "not_found"},
		{"nonexistent", directoryURL(filepath.Join(parent, "missing")), 404, "not_found"},
		{"nonexact leaf casing", directoryURL(filepath.Join(parent, "alpha")), 404, "not_found"},
		{"relative", directoryURL("Alpha"), 400, "invalid"},
		{"dot segment", directoryURL(parent + "/./Alpha"), 400, "invalid"},
		{"dot dot segment", directoryURL(parent + "/../项目/Alpha"), 400, "invalid"},
		{"separator", directoryURL(parent + "//Alpha"), 400, "invalid"},
		{"trailing separator", directoryURL(empty + "/"), 400, "invalid"},
		{"backslash", directoryURL(parent + `\Alpha`), 400, "invalid"},
		{"control", directoryURL(parent + "/\n"), 400, "invalid"},
		{"nul", directoryURL(parent + "/\x00"), 400, "invalid"},
		{"invalid UTF8", directoryURL(parent + "/\xff"), 400, "invalid"},
		{"long path", directoryURL("/" + strings.Repeat("a", 2048)), 400, "invalid"},
		{"empty parameter", directoryEndpoint + "?path=", 400, "invalid"},
		{"invalid percent encoding", directoryEndpoint + "?path=%GG", 400, "invalid"},
		{"duplicate path", directoryURL(parent) + "&path=other", 400, "invalid"},
		{"unexpected identity", directoryURL(parent) + "&node_id=remote", 400, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := callHTTP(t, server, "GET", tc.target, "", nil)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) || strings.Contains(w.Body.String(), "private-file") {
				t.Fatalf("status = %d, want %d %s, body = %s", w.Code, tc.status, tc.code, w.Body)
			}
		})
	}
}

func TestDirectoryBrowserFencesPhysicalHome(t *testing.T) {
	parent, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		parent = "/Users/Shared"
	} else if !strings.HasPrefix(parent, "/home/") {
		t.Skip("a writable scratch parent under /home is required")
	}
	scratch, err := os.MkdirTemp(parent, "aw-directory-homes-")
	if os.IsPermission(err) || os.IsNotExist(err) {
		t.Skipf("cannot create protected-home fixture: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(scratch) })
	base, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(base, "/home/") && !strings.HasPrefix(base, "/Users/") {
		t.Skip("scratch directory resolves outside the protected home roots")
	}
	for _, tc := range []struct{ name, own, variant string }{
		{"ASCII", "Alice", "alice"},
		{"Unicode", "İrem", "irem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(base, tc.name)
			home := makeDirectory(t, filepath.Join(root, tc.own))
			variant := makeDirectory(t, filepath.Join(root, tc.variant))
			homeInfo, err := os.Stat(home)
			if err != nil {
				t.Fatal(err)
			}
			variantInfo, err := os.Stat(variant)
			if err != nil {
				t.Fatal(err)
			}
			sameHome := os.SameFile(homeInfo, variantInfo)
			t.Logf("fixture names %q and %q refer to the same directory: %t", tc.own, tc.variant, sameHome)
			homeSetting := home
			if sameHome {
				homeSetting = variant
			}
			t.Setenv("HOME", homeSetting)
			project := makeDirectory(t, filepath.Join(home, "project"))
			server := serverFor(t, nil, DefaultAddress)
			headers := http.Header{"Sec-Fetch-Site": {"same-origin"}}
			got := listing(t, callHTTP(t, server, "GET", directoryEndpoint, "", headers))
			if got.Path != home || got.Selectable || got.ParentPath != "" || len(got.Items) != 1 || got.Items[0].Path != project {
				t.Fatalf("unexpected home listing: %+v", got)
			}
			got = listing(t, callHTTP(t, server, "GET", directoryURL(project), "", headers))
			if got.Path != project || !got.Selectable || got.ParentPath != home {
				t.Fatalf("unexpected project listing: %+v", got)
			}
			if sameHome {
				w := callHTTP(t, server, "GET", directoryURL(variant), "", headers)
				if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"code":"not_found"`) {
					t.Fatalf("noncanonical request: status = %d, want 404 not_found, body = %s", w.Code, w.Body)
				}
				return
			}
			private := makeDirectory(t, filepath.Join(variant, "fixture-private"))
			for _, target := range []string{variant, private} {
				w := callHTTP(t, server, "GET", directoryURL(target), "", headers)
				body := w.Body.String()
				if w.Code != http.StatusForbidden || !strings.Contains(body, `"code":"forbidden"`) || strings.Contains(body, `"items"`) || strings.Contains(body, "fixture-private") {
					t.Errorf("different home %q: status = %d, want 403 forbidden with no directory names, body = %s", filepath.Base(target), w.Code, body)
				}
			}
		})
	}
}

func TestDirectoryBrowserBoundsResponseAndScan(t *testing.T) {
	base := directoryFixture(t)
	server := serverFor(t, nil, DefaultAddress)
	t.Run("directory count", func(t *testing.T) {
		path := makeDirectory(t, filepath.Join(base, "many-directories"))
		for i := range 201 {
			makeDirectory(t, filepath.Join(path, fmt.Sprintf("dir-%03d", i)))
		}
		got := listing(t, callHTTP(t, server, "GET", directoryURL(path), "", nil))
		if !got.Truncated || len(got.Items) != 200 {
			t.Fatalf("items = %d, truncated = %t", len(got.Items), got.Truncated)
		}
		for i := 1; i < len(got.Items); i++ {
			if got.Items[i-1].Name >= got.Items[i].Name {
				t.Fatal("directory results are not sorted")
			}
		}
	})
	t.Run("file-heavy directory", func(t *testing.T) {
		path := makeDirectory(t, filepath.Join(base, "many-files"))
		for i := range 1025 {
			if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("file-%04d", i)), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		got := listing(t, callHTTP(t, server, "GET", directoryURL(path), "", nil))
		if !got.Truncated || got.Items == nil || len(got.Items) != 0 {
			t.Fatal("scan limit should be reported even when only files were encountered")
		}
	})
}

type directoryDriver struct{ provider.AgentDriver }

func (directoryDriver) Spec() domain.DriverSpec {
	return domain.DriverSpec{
		ID: "fifth", DisplayName: "Fifth", Transport: "fixture",
		ProtectedHomeEnvVars: []string{"FIFTH_HOME", "FIFTH_CONFIG", "FIFTH_UNUSED"},
	}
}

func (directoryDriver) Close() error { return nil }

func TestDirectoryBrowserProtectsConfiguredPrivateRoots(t *testing.T) {
	base := directoryFixture(t)
	parent := makeDirectory(t, filepath.Join(base, "parent"))
	data := makeDirectory(t, filepath.Join(parent, "workspace-data", "private-child"))
	codex := makeDirectory(t, filepath.Join(parent, "codex-home", "private-child"))
	pi := makeDirectory(t, filepath.Join(parent, "pi-config", "private-child"))
	claude := makeDirectory(t, filepath.Join(parent, "claude-config", "private-child"))
	fifth := makeDirectory(t, filepath.Join(parent, "fifth-home", "private-child"))
	visible := makeDirectory(t, filepath.Join(parent, "workspace-data-project"))
	alias := filepath.Join(base, "runtime-alias")
	if err := os.Symlink(filepath.Dir(data), alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Dir(codex))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Dir(pi))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Dir(claude))
	homeAlias := filepath.Join(base, "fifth-alias")
	if err := os.Symlink(filepath.Dir(fifth), homeAlias); err != nil {
		t.Fatal(err)
	}
	parentAlias := filepath.Join(base, "parent-alias")
	if err := os.Symlink(parent, parentAlias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIFTH_HOME", homeAlias)
	t.Setenv("FIFTH_CONFIG", filepath.Join(parentAlias, "later"))
	t.Setenv("FIFTH_UNUSED", "")
	t.Setenv("UNDECLARED_HOME", visible)
	registry := testBuiltinRegistry(t, nil, filepath.Join(base, "providers"))
	if err := registry.Register(directoryDriver{}); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(base, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service, err := platform.New(platform.Config{DataDir: alias}, db, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	server, err := NewServerWithConfig(Config{Address: DefaultAddress, DataDir: alias}, service, nil)
	if err != nil {
		t.Fatal(err)
	}
	later := makeDirectory(t, filepath.Join(parent, "later", "private-child"))
	for _, tc := range []struct{ name, path string }{
		{"workspace data", data}, {"Pi configuration", pi}, {"Codex configuration", codex},
		{"Claude configuration", claude}, {"driver home alias", fifth}, {"directory created after startup", later},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := callHTTP(t, server, "GET", directoryURL(tc.path), "", nil); w.Code != 403 || strings.Contains(w.Body.String(), "private-child") {
				t.Fatalf("status = %d, want 403", w.Code)
			}
		})
	}
	t.Run("parent is browseable but private roots are hidden", func(t *testing.T) {
		parentListing := listing(t, callHTTP(t, server, "GET", directoryURL(parent), "", nil))
		if parentListing.Selectable || len(parentListing.Items) != 1 || parentListing.Items[0].Path != visible {
			t.Fatal("the parent must hide private roots and allow browsing other children")
		}
	})
}

func TestDirectoryBrowserLoopbackBoundary(t *testing.T) {
	path := directoryFixture(t)
	server := serverFor(t, nil, DefaultAddress)
	origin := "http://" + server.Addr
	for _, tc := range []struct {
		name   string
		host   string
		header http.Header
		status int
	}{
		{"same origin browser GET", "", http.Header{"Sec-Fetch-Site": {"same-origin"}, "Sec-Fetch-Mode": {"same-origin"}}, 200},
		{"explicit same origin", "", http.Header{"Origin": {origin}, "Sec-Fetch-Site": {"same-origin"}}, 200},
		{"raw local client", "", nil, 200},
		{"configured development origin", "", http.Header{"Origin": {"http://localhost:5173"}, "Sec-Fetch-Site": {"cross-site"}}, 200},
		{"foreign origin", "", http.Header{"Origin": {"https://outside.invalid"}}, 403},
		{"malformed origin", "", http.Header{"Origin": {origin + "/path"}}, 403},
		{"opaque origin", "", http.Header{"Origin": {"null"}}, 403},
		{"multiple origins", "", http.Header{"Origin": {origin, origin}}, 403},
		{"foreign browser without origin", "", http.Header{"Sec-Fetch-Site": {"cross-site"}}, 403},
		{"same site different origin", "", http.Header{"Sec-Fetch-Site": {"same-site"}}, 403},
		{"malformed fetch metadata", "", http.Header{"Sec-Fetch-Site": {"same-origin", "cross-site"}}, 403},
		{"incomplete fetch metadata", "", http.Header{"Sec-Fetch-Mode": {"no-cors"}}, 403},
		{"rebinding without origin", "outside.invalid", nil, 403},
		{"rebinding with forged forwarded host", "outside.invalid", http.Header{"X-Forwarded-Host": {server.Addr}, "Origin": {origin}}, 403},
		{"different loopback port", "127.0.0.1:0", nil, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", origin+directoryURL(path), nil)
			req.Header = tc.header
			if tc.host != "" {
				req.Host = tc.host
			}
			w := httptest.NewRecorder()
			server.Handler.ServeHTTP(w, req)
			if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" || tc.status == 403 && strings.Contains(w.Body.String(), `"items"`) {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, tc.status, w.Body)
			}
		})
	}
	for _, method := range []string{"HEAD", "POST", "OPTIONS"} {
		t.Run(method, func(t *testing.T) {
			w := callHTTP(t, server, method, directoryURL(path), "", nil)
			if w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Fatalf("status = %d, want 405, Allow = %q", w.Code, w.Header().Get("Allow"))
			}
		})
	}
	t.Run("escaped route still enforces browser origin", func(t *testing.T) {
		target := strings.Replace(directoryURL(path), "/directories?", "/%64irectories?", 1)
		w := callHTTP(t, server, "GET", target, "", http.Header{"Sec-Fetch-Site": {"cross-site"}})
		if w.Code != 403 || strings.Contains(w.Body.String(), `"items"`) {
			t.Fatalf("status = %d, want 403, body = %s", w.Code, w.Body)
		}
	})
}
