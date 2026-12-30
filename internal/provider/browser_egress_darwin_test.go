package provider

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserDeliveryOnce(t *testing.T) {
	reply := darwinModelFixtureReply{browserModel: "gpt-5.4"}
	upstream, ca, posts := darwinRouteModelFixture(t, "fixture", "redirect-307", reply)
	defer upstream.Close()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("missing test CA")
	}
	dial := func(ctx context.Context, network, destination string) (net.Conn, error) {
		if network != "tcp" || destination != "chatgpt.com:443" {
			t.Error("model destination changed")
			return nil, errors.New("invalid origin")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", upstream.Listener.Addr().String())
	}
	var previous string
	for i := 0; i < 2; i++ {
		path := filepath.Join(t.TempDir(), "model-ca.pem")
		proxy, err := startDarwinModelEgress(t.Context(), path, nil, nativeChatGPTOnly, dial)
		if err != nil {
			t.Fatal("cannot open test broker")
		}
		defer proxy.Close()
		public, err := os.ReadFile(path)
		trusted := x509.NewCertPool()
		if err != nil || !trusted.AppendCertsFromPEM(public) {
			t.Fatal("missing channel CA")
		}
		local := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted}, DisableKeepAlives: true}
		address := proxy.listener.Addr().String()
		gate := &browserDelivery{channel: rand.Text(), address: address, transport: &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}}
		if !proxy.onlyBrowser(gate) || proxy.onlyBrowser(gate) {
			t.Fatal("unexpected channel replacement")
		}
		send := func(token, host, path string) int {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+address+path, strings.NewReader(`{"model":"gpt-5.4","tools":[],"input":"controlled-selection"}`))
			if err != nil {
				return 0
			}
			req.Host = host
			req.Header.Set("Authorization", "Bearer fixture")
			req.Header.Set(browserChannelHeader, token)
			result, err := local.RoundTrip(req)
			if err != nil {
				return 0
			}
			defer result.Body.Close()
			_, _ = io.Copy(io.Discard, result.Body)
			return result.StatusCode
		}
		const endpoint = "/backend-api/codex/responses"
		if send(gate.channel, address, endpoint) != 403 {
			t.Fatal("accepted an unapproved request")
		}
		gate.armed.Store(true)
		if send(previous, address, endpoint) != 403 || send(gate.channel, "wrong.invalid", endpoint) != 403 || send(gate.channel, address, endpoint+"?redirect") != 403 || send(gate.channel, address, "/responses") != 403 {
			t.Fatal("accepted wrong client or destination")
		}
		if i == 1 {
			if posts.Load() != 1 || gate.used.Load() {
				t.Fatal("replayed previous login after restart")
			}
			break
		}
		if posts.Load() != 0 || gate.used.Load() {
			t.Fatal("model contacted before approval")
		}
		result := make(chan int, 8)
		for range 8 {
			go func() { result <- send(gate.channel, address, endpoint) }()
		}
		redirects, refused := 0, 0
		for range 8 {
			switch <-result {
			case 502:
				redirects++
			case 403:
				refused++
			}
		}
		if redirects != 1 || refused != 7 || posts.Load() != 1 || !gate.used.Load() {
			t.Fatalf("unexpected request counts refused=%d redirects=%d upstream=%d", refused, redirects, posts.Load())
		}
		if err := proxy.Close(); err != nil {
			t.Fatal("could not close the private channel")
		}
		previous = gate.channel
	}
}
