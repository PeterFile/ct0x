package provider

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMessageRouteDarwinProtectsAuthAndHidesSiblingFiles(t *testing.T) {
	private := canonicalPath(t.TempDir())
	siblings := canonicalPath(t.TempDir())
	auth := filepath.Join(siblings, "auth.json")
	credential := []byte("synthetic auth for route sandbox\n")
	if err := os.WriteFile(auth, credential, 0600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(siblings, "outside.txt")
	if err := os.WriteFile(sibling, []byte("sibling\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := canonicalPath("/bin/bash")
	file, err := executableStat(shell)
	if err != nil {
		t.Fatal(err)
	}
	control := routeControl{
		dir: private, cwd: filepath.Join(private, "cwd"), home: filepath.Join(private, "home"),
		tmp: filepath.Join(private, "tmp"), profile: filepath.Join(private, "codex"),
		auth: auth, alias: filepath.Join(private, "codex", "auth.json"),
		executable: &executableBinding{files: []executableFile{file}},
	}
	control.executable.selection.Path = shell
	if err := control.prepare(); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(private, "cwd", "worked")
	cmd, err := control.command(t.Context(), "", "-c", `
IFS= read -r fixture < "$CODEX_HOME/auth.json" || exit 51
[ "$fixture" = "synthetic auth for route sandbox" ] || exit 52
if (printf modified > "$CODEX_HOME/auth.json") 2>/dev/null; then exit 53; fi
if (printf modified > "$1") 2>/dev/null; then exit 54; fi
if (IFS= read -r other < "$2") 2>/dev/null; then exit 55; fi
if (printf modified > "$2") 2>/dev/null; then exit 56; fi
[ "$CODEX_REFRESH_TOKEN_URL_OVERRIDE" = "https://127.0.0.1:1/unavailable" ] || exit 57
[ "$CODEX_REVOKE_TOKEN_URL_OVERRIDE" = "https://127.0.0.1:1/unavailable" ] || exit 58
[ -z "$HTTPS_PROXY" ] || exit 59
[ -z "$CODEX_CA_CERTIFICATE" ] || exit 60
printf ok > "$3"
`, "fixture", auth, sibling, mark)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic control containment: %v: %s", err, raw)
	}
	body, err := os.ReadFile(mark)
	if err != nil || string(body) != "ok" {
		t.Fatalf("authorized private write: %q %v", body, err)
	}
	body, err = os.ReadFile(auth)
	if err != nil || !slices.Equal(body, credential) {
		t.Fatalf("synthetic original authentication was changed: %v", err)
	}
	if link, err := os.Readlink(control.alias); err != nil || link != auth {
		t.Fatalf("expected auth symlink: %v", err)
	}

	if err := os.WriteFile(control.proxyCAPath(), []byte("synthetic proxy root\n"), 0600); err != nil {
		t.Fatal(err)
	}
	proxyCmd, err := control.command(t.Context(), "127.0.0.1:43210", "-c", `
IFS= read -r fixture < "$CODEX_CA_CERTIFICATE" || exit 61
[ "$fixture" = "synthetic proxy root" ] || exit 62
if (printf modified > "$CODEX_CA_CERTIFICATE") 2>/dev/null; then exit 63; fi
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"HTTPS_PROXY=https://127.0.0.1:43210", "NO_PROXY=127.0.0.1,localhost",
		"CODEX_CA_CERTIFICATE=" + control.proxyCAPath(),
		"CODEX_REFRESH_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
		"CODEX_REVOKE_TOKEN_URL_OVERRIDE=https://127.0.0.1:1/unavailable",
	} {
		if !slices.Contains(proxyCmd.Env, want) {
			t.Errorf("isolated command is missing %s", want)
		}
	}
	if raw, err := proxyCmd.CombinedOutput(); err != nil {
		t.Fatalf("proxy CA containment: %v: %s", err, raw)
	}
}

func TestMessageRouteCredentialIdentityRejectsNonregularFiles(t *testing.T) {
	root := t.TempDir()
	if _, err := routeAuthIdentity(root); err == nil {
		t.Fatal("a directory was accepted as an authentication file")
	}
	if _, err := routeAuthIdentity(filepath.Join(root, "absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing authentication file: %v", err)
	}
}

func TestMessageRouteDarwinRejectsNonLoopbackProxy(t *testing.T) {
	for _, proxy := range []string{"127.0.0.1:0", "127.0.0.2:32801", "localhost:32801", "[::1]:32801", "192.0.2.1:32801"} {
		command, err := (routeControl{}).command(t.Context(), proxy, "app-server")
		if command != nil || !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("proxy %q reached the sandbox command: %v", proxy, err)
		}
	}
}
