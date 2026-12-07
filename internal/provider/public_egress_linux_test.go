package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPublicEgressLinuxTunnelAndValidation(t *testing.T) {
	ctx := t.Context()
	public := netip.MustParseAddr("151.101.0.223")
	var resolves []string
	var dials []netip.AddrPort
	dial := linuxPublicEgressDial{
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			resolves = append(resolves, host)
			switch host {
			case "mixed.example.":
				return []netip.Addr{public, netip.MustParseAddr("127.0.0.1")}, nil
			case "local.example.":
				return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
			case "many.example.":
				out := make([]netip.Addr, 33)
				for i := range out {
					out[i] = public
				}
				return out, nil
			case "allowed.example.":
				return []netip.Addr{public}, nil
			default:
				return nil, domain.Forbidden
			}
		},
		connect: func(_ context.Context, addr netip.AddrPort) (net.Conn, error) {
			dials = append(dials, addr)
			left, right := net.Pipe()
			_ = right.Close()
			return left, nil
		},
	}

	for _, rejected := range []string{
		"allowed.example:80", "localhost:443", "box.local:443", "svc.internal:443",
		"127.0.0.1:443", "10.0.0.1:443", "169.254.169.254:443",
		"[fe80::1]:443", "[::ffff:151.101.0.223]:443",
		"mixed.example:443", "local.example:443", "many.example:443",
	} {
		if conn, err := dial.tunnel(ctx, "tcp", rejected); conn != nil || !errors.Is(err, domain.Forbidden) {
			t.Fatalf("target %q: conn=%v err=%v", rejected, conn, err)
		}
	}
	if len(dials) != 0 {
		t.Fatalf("rejected target triggered dial: %v", dials)
	}

	accepted, err := dial.tunnel(ctx, "tcp", "Allowed.Example:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = accepted.Close()
	if !slices.Equal(dials, []netip.AddrPort{netip.AddrPortFrom(public, 443)}) ||
		!slices.Equal(resolves, []string{"mixed.example.", "local.example.", "many.example.", "allowed.example."}) {
		t.Fatalf("resolves=%v dials=%v", resolves, dials)
	}

	cert, upstreamCA, err := nativeControlTLSFor([]string{"packages.example.invalid"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pkg" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "linux-public-egress-ok")
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	upstream.StartTLS()
	defer upstream.Close()

	var upstreamDials atomic.Int32
	root, err := os.MkdirTemp("/tmp", "aw-lin-egress-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	egressDir := filepath.Join(root, "egress")
	egress, sockPath, caPath, err := startLinuxPublicEgress(ctx, egressDir, linuxPublicEgressDial{
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "packages.example.invalid." {
				return []netip.Addr{public}, nil
			}
			return nil, domain.Forbidden
		},
		connect: func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
			upstreamDials.Add(1)
			if addr != netip.AddrPortFrom(public, 443) {
				return nil, domain.Forbidden
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", upstream.Listener.Addr().String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer egress.Close()

	proxyCAPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(proxyCAPEM) || !roots.AppendCertsFromPEM(upstreamCA) {
		t.Fatal("failed to load egress/upstream CA certificates")
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) {
				return &url.URL{Scheme: "https", Host: "127.0.0.1:443"}, nil
			},
			DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				if err != nil {
					return nil, err
				}
				return tls.Client(conn, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1"}), nil
			},
			TLSClientConfig: &tls.Config{RootCAs: roots},
		},
	}

	resp, err := client.Get("https://packages.example.invalid/pkg")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "linux-public-egress-ok" || upstreamDials.Load() != 1 {
		t.Fatalf("status=%d body=%q dials=%d", resp.StatusCode, body, upstreamDials.Load())
	}

	for _, blocked := range []string{"https://127.0.0.1/x", "https://169.254.169.254/latest"} {
		resp, err := client.Get(blocked)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatalf("blocked URL %q succeeded unexpectedly", blocked)
		}
	}
	if upstreamDials.Load() != 1 {
		t.Fatalf("blocked URL dialed upstream: dials=%d", upstreamDials.Load())
	}
}
