package provider

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestBrowserProtectedHostCannotReadProfile(t *testing.T) {
	if !offlineSandboxAvailable() {
		t.Skip("requires the platform sandbox")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "private-browser-fixture", "profile")
	work := filepath.Join(root, "model")
	for _, path := range []string{host, work} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	private := filepath.Join(host, "marker")
	allowed := filepath.Join(work, "visible")
	link := filepath.Join(work, "link")
	if err := os.WriteFile(private, []byte("isolated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(allowed, []byte("available"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	control := routeControl{dir: work, home: work, cwd: work, tmp: work, profile: work, auth: filepath.Join(work, "test-only"), alias: filepath.Join(work, "test-alias"),
		executable: &executableBinding{selection: domain.ProviderSelection{Path: "/bin/cat"}}}
	for _, path := range []string{allowed, private, link} {
		cmd, err := control.command(t.Context(), "", path)
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.Output()
		if path == allowed {
			if err != nil || !bytes.Equal(out, []byte("available")) {
				t.Fatal("sandbox control failed", err)
			}
		} else if err == nil || len(out) != 0 {
			t.Fatal("dedicated browser profile became readable")
		}
	}
}

func TestBrowserInstalledCodexDoesNotRetry(t *testing.T) {
	for _, model := range []string{"gpt-5.4", "gpt-6.2", "gpt-6.2-sol"} {
		modes := []string{"browser-success", "browser-lost", "unauthorized"}
		if model == "gpt-5.4" {
			modes = append(modes, "not-modified", "redirect-307", "redirect-308")
		}
		for _, mode := range modes {
			t.Run(model+"/"+mode, func(t *testing.T) {
				reply := darwinModelFixtureReply{browserModel: model, proposal: "controlled response"}
				runDarwinInstalledModel(t, reply, mode, func(ctx context.Context, prepare func(context.Context) (routeLaunch, error)) error {
					req := domain.RunRequest{Model: model, SystemPrompt: "Use only the current private chat."}
					dispatch := func(ctx context.Context, ready func() bool, send domain.BrowserSend) error {
						if !ready() {
							return domain.PreconditionFailed
						}
						return send("controlled-selection", func(write func() error) error { return write() })
					}
					receipt, err := runProtectedBrowser(ctx, req, domain.ProviderSelection{ID: "codex"}, prepare, dispatch, func(domain.ProviderEvent) error { return nil })
					if mode == "browser-success" {
						if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "controlled response" || receipt.Usage == nil || receipt.NativeSessionID != "" {
							return errors.New("未取得受限模型成功回执")
						}
					} else if err == nil || receipt.State != domain.RunUnknown || receipt.Text != "" {
						return errors.New("未保留未确认的模型回执")
					}
					return nil
				})
			})
		}
	}
}

func TestBrowserNamedAccountIdentity(t *testing.T) {
	if !offlineSandboxAvailable() {
		t.Skip("requires the platform sandbox")
	}
	dir := canonicalPath(t.TempDir())
	account := filepath.Join(dir, "account")
	if err := os.Mkdir(account, 0700); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(account, "auth.json")
	if err := os.WriteFile(auth, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	path := canonicalPath("/bin/cat")
	r := testRegistry(t, map[string]string{"codex": path}, dir)
	defer r.Close()
	d, _ := r.lookup("codex")
	p := d.driver.(*codexDriver)
	file, err := executableStat(path)
	if err != nil {
		t.Fatal(err)
	}
	p.rememberExecutable(&executableBinding{version: "0.172.0", selection: domain.ProviderSelection{ID: "codex", Path: path, Version: "codex-cli 0.172.0", ExecutableIdentity: file.fingerprint(), Transport: "app-server"}, files: []executableFile{file}})
	req := domain.RunRequest{ProviderID: "codex", Model: "gpt-5.4", AccountHome: account, AccountID: "account", AccountRevision: 2}
	unverified := req
	unverified.Model = "gpt-5.5"
	if _, err := r.BrowserBinding(t.Context(), unverified); err == nil {
		t.Fatal("allowed a model with undeclared patch tools")
	}
	host, key, err := r.browserHost(t.Context(), req)
	if err != nil || key == "" || !host.current() || host.auth != auth {
		t.Fatal("did not use assigned account", err)
	}
	p.UseBinary(domain.ProviderChoice{ProviderBinary: domain.ProviderBinary{Path: "/other"}})
	if host.current() {
		t.Fatal("selection change did not revoke the bound account")
	}
	if _, err := r.BrowserBinding(t.Context(), req); err == nil {
		t.Fatal("used a previous executable after selection changed")
	}
	p.UseBinary(domain.ProviderChoice{})
	catalog := filepath.Join(account, "models_cache.json")
	if err := os.WriteFile(catalog, []byte(`{"models":[{"slug":"gpt-5.4","apply_patch_tool_type":"freeform"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if host.current() {
		t.Fatal("allowed newly enabled model tools")
	}
	if err := os.Remove(catalog); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(auth, auth+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(auth+".old", auth); err != nil {
		t.Fatal(err)
	}
	if host.current() {
		t.Fatal("reused a replaced identity")
	}
	if _, err := r.BrowserBinding(t.Context(), req); err == nil {
		t.Fatal("followed account link")
	}
}

func TestBrowserLoginSeal(t *testing.T) {
	dir := canonicalPath(t.TempDir())
	profile := filepath.Join(dir, "codex")
	auth := filepath.Join(dir, "fixture")
	c := routeControl{browser: true, dir: dir, profile: profile, auth: auth, alias: filepath.Join(profile, "auth.json")}
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.sealBrowserLogin() {
		t.Fatal("accepted missing alias")
	}
	if err := os.Symlink(auth+"-other", c.alias); err != nil {
		t.Fatal(err)
	}
	if c.sealBrowserLogin() {
		t.Fatal("accepted replaced alias")
	}
	if err := os.Remove(c.alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(auth, c.alias); err != nil {
		t.Fatal(err)
	}
	ordinary := c
	ordinary.browser = false
	if ordinary.sealBrowserLogin() || !c.sealBrowserLogin() || c.sealBrowserLogin() {
		t.Fatal("unexpected login seal")
	}
	if value, err := os.ReadFile(auth); err != nil || string(value) != "synthetic" {
		t.Fatal("modified account source")
	}
}
