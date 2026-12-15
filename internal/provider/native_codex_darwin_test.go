package provider

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const (
	darwinFixtureRegistry      = "packages.example.invalid"
	darwinFixtureMixedRegistry = "mixed.example.invalid"
)

type darwinCodexEgressFixture struct {
	dial                           darwinPublicEgressDial
	caPath, unrelatedURL           string
	resolves, mixedResolves, dials atomic.Int32
	endpoint, unrelated            atomic.Int32
}

func startDarwinCodexEgressFixture(t *testing.T, worktree string) *darwinCodexEgressFixture {
	t.Helper()
	fixture := &darwinCodexEgressFixture{caPath: filepath.Join(worktree, "fixture-upstream-ca.pem")}
	cert, ca, err := nativeControlTLSFor([]string{darwinFixtureRegistry, darwinFixtureMixedRegistry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.caPath, ca, 0600); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.endpoint.Add(1)
		if r.Method != http.MethodGet || r.Host != darwinFixtureRegistry || r.URL.Path != "/repo" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("worker forwarded an unexpected synthetic upstream request")
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "synthetic-upstream")
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	unrelated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fixture.unrelated.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(unrelated.Close)
	fixture.unrelatedURL = unrelated.URL
	public := netip.MustParseAddr("151.101.0.223")
	fixture.dial = darwinPublicEgressDial{
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case darwinFixtureRegistry + ".":
				fixture.resolves.Add(1)
				return []netip.Addr{public}, nil
			case darwinFixtureMixedRegistry + ".":
				fixture.mixedResolves.Add(1)
				return []netip.Addr{public, netip.MustParseAddr("127.0.0.1")}, nil
			default:
				t.Errorf("unexpected worker DNS lookup for %q", host)
				return nil, domain.Forbidden
			}
		},
		route: func(_ context.Context, address netip.Addr) error {
			if address != public {
				t.Errorf("worker passed an invalid upstream address to route validation: %s", address)
				return domain.Forbidden
			}
			return nil
		},
		connect: func(ctx context.Context, destination netip.AddrPort) (net.Conn, error) {
			fixture.dials.Add(1)
			if destination != netip.AddrPortFrom(public, 443) {
				t.Errorf("worker attempted to dial an unverified destination: %s", destination)
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", upstream.Listener.Addr().String())
		},
	}
	return fixture
}

func (fixture *darwinCodexEgressFixture) command(mode domain.NetworkMode) string {
	const curlArgs = "-fsS --connect-timeout 1 --max-time 3"
	const curl = "/usr/bin/curl -q " + curlArgs
	direct := "if " + curl + " --noproxy '*' " + darwinCodexFixtureQuote(fixture.unrelatedURL) + " >/dev/null 2>&1; then exit 56; fi; "
	if mode == domain.NetworkOffline {
		return direct + "if test -n \"$HTTPS_PROXY$https_proxy$AW_PUBLIC_EGRESS_CA\"; then exit 55; fi; "
	}
	ca := " --cacert " + darwinCodexFixtureQuote(fixture.caPath)
	proxy := curl + ` --noproxy '' --proxy "$HTTPS_PROXY" --proxy-cacert "$AW_PUBLIC_EGRESS_CA"` + ca
	command := direct + `case "$HTTPS_PROXY" in https://127.0.0.1:*) ;; *) exit 58;; esac; ` +
		`test -r "$AW_PUBLIC_EGRESS_CA" || exit 59; ` +
		`if (printf bad >> "$AW_PUBLIC_EGRESS_CA") 2>/dev/null; then exit 62; fi; ` +
		"response=$(/usr/bin/curl " + curlArgs + ca + " https://" + darwinFixtureRegistry + "/repo) && " +
		`test "$response" = synthetic-upstream || exit 60; `
	for _, host := range []string{"127.0.0.1", "10.101.2.3", "[::ffff:127.0.0.1]", darwinFixtureMixedRegistry} {
		command += "if connect_code=$(" + proxy + " -o /dev/null -w '%{http_connect}' " +
			darwinCodexFixtureQuote("https://"+host+"/repo") + ` 2>/dev/null); then exit 61; fi; test "$connect_code" = 403 || exit 63; `
	}
	return command
}

func (fixture *darwinCodexEgressFixture) check(t *testing.T, mode domain.NetworkMode) {
	t.Helper()
	var expected int32
	if mode == domain.NetworkPublicEgress {
		expected = 1
	}
	resolved, mixed, dials := fixture.resolves.Load(), fixture.mixedResolves.Load(), fixture.dials.Load()
	upstream, unrelated := fixture.endpoint.Load(), fixture.unrelated.Load()
	if resolved != expected || mixed != expected || dials != expected || upstream != expected || unrelated != 0 {
		t.Fatalf("worker egress %s: allowed lookups=%d mixed lookups=%d pinned dials=%d upstream responses=%d unrelated requests=%d",
			mode, resolved, mixed, dials, upstream, unrelated)
	}
	t.Logf("worker egress %s: allowed lookups=%d mixed lookups=%d pinned dials=%d upstream responses=%d unrelated requests=%d",
		mode, resolved, mixed, dials, upstream, unrelated)
}

func darwinCodexFixtureQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}

func TestVerifyDarwinNativeScopeRequest(t *testing.T) {
	root, key, _, err := workspacefs.ResolveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	subPath, subKey, _, err := workspacefs.ResolveRoot(sub)
	if err != nil {
		t.Fatal(err)
	}
	baseReq := func() domain.RunRequest {
		return domain.RunRequest{
			ProviderID: "pi",
			CWD:        root,
			NativeScope: &domain.NativeExecutionScope{
				NodeID:     "local",
				WorkingDir: root,
				Roots:      []domain.NativeExecutionRoot{{GrantID: "g1", Path: root, ResourceKey: key, Writable: true}},
			},
		}
	}
	if err := verifyDarwinNativeScopeRequest(baseReq(), "", "pi"); err != nil {
		t.Fatalf("valid non-worktree scope rejected: %v", err)
	}

	req := baseReq()
	req.NativeScope.WorktreeGit = &domain.NativeWorktreeGit{SourceRoot: root, BaseCommit: "abc"}
	if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for WorktreeGit, got %v", err)
	}

	req = baseReq()
	req.NativeScope.GitControlFile = filepath.Join(root, ".git")
	if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for GitControlFile, got %v", err)
	}

	req = baseReq()
	req.NativeScope.Roots[0].ResourceKey = "wrong-key"
	if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for mismatched key, got %v", err)
	}

	req = baseReq()
	req.NativeScope.Roots = append(req.NativeScope.Roots, domain.NativeExecutionRoot{GrantID: "dup", Path: root, ResourceKey: key})
	if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for duplicate key, got %v", err)
	}

	req = baseReq()
	if err := verifyDarwinNativeScopeRequest(req, subPath, "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed for scratch overlap, got %v", err)
	}

	req = baseReq()
	other, otherKey, _, err := workspacefs.ResolveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	req.NativeScope.Roots = []domain.NativeExecutionRoot{{GrantID: "other", Path: other, ResourceKey: otherKey}}
	if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("expected PreconditionFailed when CWD is ungranted, got %v", err)
	}

	sysKeyRoot, sysKey, _, err := workspacefs.ResolveRoot("/System")
	if err == nil {
		req = baseReq()
		req.CWD = sysKeyRoot
		req.NativeScope.WorkingDir = sysKeyRoot
		req.NativeScope.Roots = []domain.NativeExecutionRoot{{GrantID: "sys", Path: sysKeyRoot, ResourceKey: sysKey}}
		if err := verifyDarwinNativeScopeRequest(req, "", "pi"); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("expected Forbidden for /System, got %v", err)
		}
	}
	_ = subKey
}
