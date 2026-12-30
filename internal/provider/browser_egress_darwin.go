package provider

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"

	"agentworkspace/internal/domain"
)

const browserChannelHeader = "X-Ct0x-Channel"

type browserDelivery struct {
	address, channel string
	transport        *http.Transport
	armed, used      atomic.Bool
}

func (c routeControl) modelLaunch(ctx context.Context, host routeHost, proxy *nativeModelEgress, roots *x509.CertPool) (routeLaunch, error) {
	address := proxy.listener.Addr().String()
	cmd, err := c.command(ctx, address, "app-server", "--strict-config", "--listen", "stdio://")
	if err != nil {
		return routeLaunch{}, err
	}
	l := routeLaunch{command: cmd, dir: c.cwd, current: host.checkProfile(c.profile), kernel: true, stop: func() { _ = proxy.Close() }}
	if !c.browser {
		return l, nil
	}
	if host.browserModel == "" {
		return routeLaunch{}, domain.PreconditionFailed
	}
	channel := rand.Text()
	if err := os.WriteFile(filepath.Join(c.profile, "config.toml"), []byte(browserConfig(address)), 0600); err != nil {
		return routeLaunch{}, err
	}
	cmd.Env = append(cmd.Env, "CT0X_BROWSER_CHANNEL="+channel)
	delivery := &browserDelivery{address: address, channel: channel, transport: &http.Transport{
		DialContext: proxy.dial, DisableCompression: true, DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
	l.sealBrowserLogin = func() bool { return c.sealBrowserLogin() && proxy.onlyBrowser(delivery) }
	l.authorizeBrowser = func() bool { return delivery.armed.CompareAndSwap(false, true) }
	return l, nil
}

func (d *browserDelivery) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const path = "/backend-api/codex/responses"
	values := r.Header.Values(browserChannelHeader)
	if !d.armed.Load() || r.TLS == nil || r.Method != http.MethodPost || r.Host != d.address || r.RequestURI != path ||
		len(values) != 1 || d.channel == "" || subtle.ConstantTimeCompare([]byte(values[0]), []byte(d.channel)) != 1 ||
		r.ContentLength <= 0 || r.ContentLength > 4<<20 || len(r.TransferEncoding) != 0 || !d.used.CompareAndSwap(false, true) {
		http.Error(w, "本轮转交不可用", http.StatusForbidden)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "https://chatgpt.com"+path, r.Body)
	if err != nil {
		http.Error(w, "本轮请求无效", http.StatusBadRequest)
		return
	}
	req.ContentLength = r.ContentLength
	req.Header = r.Header.Clone()
	for _, name := range []string{browserChannelHeader, "Connection", "Proxy-Authorization", "Proxy-Connection", "Upgrade", "TE", "Trailer", "Keep-Alive"} {
		req.Header.Del(name)
	}
	response, err := d.transport.RoundTrip(req)
	if err != nil {
		http.Error(w, "未取得服务商回执", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 && response.StatusCode < 400 || response.StatusCode == http.StatusUnauthorized {
		http.Error(w, "服务商未接受本轮请求", http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Content-Type", "Content-Encoding", "Retry-After"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}
