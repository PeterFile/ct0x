package shell_test

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"agentworkspace/client/shell"
)

func issue(t *testing.T, root *tls.Certificate, dns string) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "ct0x test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature,
	}
	parent, signer := cert, any(key)
	switch {
	case root == nil:
		cert.IsCA = true
		cert.BasicConstraintsValid = true
		cert.KeyUsage |= x509.KeyUsageCertSign
	case dns != "":
		cert.DNSNames = []string{dns}
		cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	default:
		cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	if root != nil {
		parent, signer = root.Leaf, root.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, parent, pub, signer)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func paired(t *testing.T, root tls.Certificate, dns string, handler http.HandlerFunc) shell.Profile {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	roots := x509.NewCertPool()
	roots.AddCert(root.Leaf)
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{issue(t, &root, dns)}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return shell.Profile{DataDir: t.TempDir(), Root: root.Leaf, Device: issue(t, &root, ""),
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != "ct0x.internal:443" {
				t.Error("非固定上游")
			}
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}
}

func open(t *testing.T, p *shell.Profile, local ...http.Handler) *shell.View {
	t.Helper()
	v, err := shell.Open(fstest.MapFS{
		"index.html":    {Data: []byte("<html><head></head></html>")},
		"assets/app.js": {Data: []byte("app()")},
	}, p, local...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return v
}

func request(t *testing.T, v *shell.View, method, path, body string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(method, v.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(v.Cookie())
	r.Header.Set("Origin", strings.TrimSuffix(v.URL(), "/"))
	return r
}

func send(t *testing.T, r *http.Request, want int) *http.Response {
	t.Helper()
	c := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want || resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Location") != "" {
		t.Fatalf("状态 %d，预期 %d 且无 Cookie 或跳转", resp.StatusCode, want)
	}
	return resp
}

func body(t *testing.T, r *http.Response) string {
	t.Helper()
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestProtectedView(t *testing.T) {
	v := open(t, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_client/control/scan" || r.Header.Get("Cookie") != "" {
			t.Error("本地入口路径或会话处理有误")
		}
		w.WriteHeader(204)
	}))
	cookie := v.Cookie()
	if !cookie.HttpOnly || !cookie.Expires.IsZero() || cookie.SameSite != http.SameSiteStrictMode || strings.Contains(v.URL(), cookie.Value) {
		t.Fatal("会话属性无效")
	}
	for _, path := range []string{"", "assets/app.js", "_client/state", "_client/control/scan", "api/v1/events", "api/v1/attachments", "api/v1/terminals/output"} {
		r := request(t, v, "GET", path, "")
		r.Header.Del("Cookie")
		send(t, r, 403)
	}
	for _, bad := range []func(*http.Request){
		func(r *http.Request) { r.Host = "localhost" },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Add("Origin", "http://localhost") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		func(r *http.Request) { r.AddCookie(cookie) },
	} {
		r := request(t, v, "POST", "_client/control/scan", "")
		bad(r)
		send(t, r, 403)
	}
	send(t, request(t, v, "POST", "_client/control/scan", ""), 204)
	send(t, request(t, v, "PUT", "_client/state", "{}"), 403)
	send(t, request(t, v, "GET", "api/v1/events", ""), 404)
	r := request(t, v, "GET", "", "")
	r.Header.Del("Origin")
	resp := send(t, r, 200)
	page := body(t, resp)
	if strings.Contains(page, cookie.Value) || !strings.Contains(page, `name="ct0x-client"`) || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("首页会话隔离失效")
	}
	if body(t, send(t, request(t, v, "GET", "assets/app.js", ""), 200)) != "app()" {
		t.Fatal("缺少应用脚本")
	}
}

func TestProxyStreamAndWrites(t *testing.T) {
	var writes atomic.Int32
	cancelled := make(chan struct{})
	root := issue(t, nil, "")
	p := paired(t, root, shell.ServerName, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != shell.ServerName || len(r.TLS.VerifiedChains) == 0 || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Forwarded-Host") != "" {
			t.Error("请求身份或请求头不符")
		}
		w.Header().Set("Set-Cookie", "bad=1")
		switch r.URL.Path {
		case "/api/v1/events":
			defer close(cancelled)
			if r.Header.Get("Last-Event-ID") != "prev" {
				t.Error("游标丢失")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: first\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/api/v1/redirect":
			http.Redirect(w, r, "https://example.invalid/", 302)
		case "/api/v1/lost":
			writes.Add(1)
			panic(http.ErrAbortHandler)
		case "/api/v1/attachments":
			content, err := io.ReadAll(r.Body)
			if err != nil || string(content) != "bytes" || r.URL.Query().Get("name") != "a" || r.Header.Get("Idempotency-Key") != "one" {
				t.Error("附件请求有误")
			}
			w.WriteHeader(201)
		default:
			t.Error("意外上游请求")
		}
	})
	v := open(t, &p)
	for _, path := range []string{"api/v1/../other", "api/v1/%2felse", "/example.invalid/"} {
		send(t, request(t, v, "GET", path, ""), 403)
	}
	r := request(t, v, "POST", "api/v1/attachments?name=a", "bytes")
	r.Header.Set("Idempotency-Key", "one")
	r.Header.Set("X-Forwarded-Host", "example.invalid")
	r.Header.Set("Authorization", "bad")
	send(t, r, 201)
	send(t, request(t, v, "GET", "api/v1/redirect", ""), 502)
	r = request(t, v, "POST", "api/v1/lost", "")
	r.Header.Set("Idempotency-Key", "two")
	send(t, r, 502)
	if writes.Load() != 1 {
		t.Fatal("回执丢失后重复写入")
	}
	r = request(t, v, "GET", "api/v1/events", "")
	r.Header.Set("Last-Event-ID", "prev")
	resp := send(t, r, 200)
	if line, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || line != "data: first\n" {
		t.Fatal("未收到首帧")
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("关闭后上游仍在订阅")
	}
}

func TestPinnedTLS(t *testing.T) {
	root := issue(t, nil, "")
	unexpected := func(http.ResponseWriter, *http.Request) { t.Error("错主机收到业务请求") }
	p := paired(t, root, "else.internal", unexpected)
	send(t, request(t, open(t, &p), "GET", "api/v1/events", ""), 502)
	p.DialContext = paired(t, issue(t, nil, ""), shell.ServerName, unexpected).DialContext
	send(t, request(t, open(t, &p), "GET", "api/v1/events", ""), 502)
	p.Device = issue(t, nil, "")
	if v, err := shell.Open(fstest.MapFS{"index.html": {Data: []byte("<head>")}}, &p); err == nil {
		v.Close()
		t.Fatal("接受了非配对身份")
	}
}

func TestRestoreOnlyPairedPartition(t *testing.T) {
	root := issue(t, nil, "")
	p := paired(t, root, shell.ServerName, nil)
	values := map[string]string{
		"aw:v1:draft:chat":   `{"content":"草稿"}`,
		"aw:v1:writes":       `[{"key":"pending"}]`,
		"aw:v1:event-cursor": `"cursor"`,
		"aw:v1:locale":       `"en-US"`,
	}
	save := func(v *shell.View, key string, value any, want int) {
		t.Helper()
		update, err := json.Marshal(map[string]any{"key": key, "value": value})
		if err != nil {
			t.Fatal(err)
		}
		send(t, request(t, v, "PUT", "_client/state", string(update)), want)
	}
	check := func(v *shell.View, want map[string]string) {
		t.Helper()
		data := body(t, send(t, request(t, v, "GET", "_client/state", ""), 200))
		var got map[string]string
		if json.Unmarshal([]byte(data), &got) != nil || got == nil || !maps.Equal(got, want) {
			t.Fatal("恢复内容与身份不符")
		}
	}
	v := open(t, &p)
	for k, val := range values {
		save(v, k, val, 204)
	}
	save(v, "other", "{}", 400)
	send(t, request(t, v, "PUT", "_client/state", `{"key":"aw:v1:writes"}`), 400)
	check(v, values)
	reopened := open(t, &p)
	v.Close()
	if reopened.URL() == v.URL() {
		t.Fatal("未验证换端口")
	}
	stale := request(t, reopened, "GET", "_client/state", "")
	stale.Header.Del("Cookie")
	stale.AddCookie(v.Cookie())
	send(t, stale, 403)
	check(reopened, values)
	other := p
	other.Device = issue(t, &root, "")
	check(open(t, &other), nil)
	secondRoot := issue(t, nil, "")
	second := p
	second.Root = secondRoot.Leaf
	der, err := x509.CreateCertificate(rand.Reader, p.Device.Leaf, second.Root, p.Device.Leaf.PublicKey, secondRoot.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	second.Device.Certificate = [][]byte{der}
	second.Device.Leaf = nil
	check(open(t, &second), nil)
	save(reopened, "aw:v1:writes", nil, 204)
	delete(values, "aw:v1:writes")
	reopened.Close()
	check(open(t, &p), values)
}

func TestStorageFailureDoesNotAcknowledge(t *testing.T) {
	p := paired(t, issue(t, nil, ""), shell.ServerName, nil)
	v := open(t, &p)
	if err := os.WriteFile(filepath.Join(p.DataDir, "views"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	send(t, request(t, v, "PUT", "_client/state", `{"key":"aw:v1:writes","value":"[]"}`), 500)
	if body(t, send(t, request(t, v, "GET", "_client/state", ""), 200)) != "{}" {
		t.Fatal("写入失败后发布了新记录")
	}
}

func TestReconnectUsesFreshTransport(t *testing.T) {
	root := issue(t, nil, "")
	stale := paired(t, root, shell.ServerName, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "stale")
	})
	current := paired(t, root, shell.ServerName, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/events" {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		io.WriteString(w, "current")
	})
	var moved atomic.Bool
	p := stale
	p.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if moved.Load() {
			return current.DialContext(ctx, network, address)
		}
		return stale.DialContext(ctx, network, address)
	}
	v := open(t, &p)
	if body(t, send(t, request(t, v, "GET", "api/v1/projects", ""), 200)) != "stale" {
		t.Fatal("未建立旧连接")
	}
	moved.Store(true)
	r := request(t, v, "GET", "api/v1/events", "")
	r.Header.Set("Accept", "text/event-stream")
	if body(t, send(t, r, 200)) != "current" {
		t.Fatal("重新订阅时仍在使用旧网络的连接")
	}
	if body(t, send(t, request(t, v, "GET", "api/v1/projects", ""), 200)) != "current" {
		t.Fatal("恢复后的查询仍在使用旧连接")
	}
}

func TestTruncatedWriteKeepsResponseHeaders(t *testing.T) {
	var writes atomic.Int32
	p := paired(t, issue(t, nil, ""), shell.ServerName, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, "ready")
			return
		}
		writes.Add(1)
		if r.Header.Get("Idempotency-Key") != "original" {
			t.Error("未保留原幂等键")
		}
		w.Header().Set("Content-Length", "20")
		w.WriteHeader(http.StatusCreated)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	v := open(t, &p)
	if body(t, send(t, request(t, v, "GET", "api/v1/projects", ""), 200)) != "ready" {
		t.Fatal("未建立回环连接")
	}
	r := request(t, v, "POST", "api/v1/projects", "{}")
	r.Header.Set("Idempotency-Key", "original")
	response := send(t, r, http.StatusCreated)
	if _, err := io.ReadAll(response.Body); err == nil || writes.Load() != 1 {
		t.Fatal("回执中断未被识别或写入已重复")
	}
}

func TestTerminalWindowHeadersStayOnThePairedConnection(t *testing.T) {
	p := paired(t, issue(t, nil, ""), shell.ServerName, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CT0X-Terminal-Window") != "window" || r.Header.Get("X-CT0X-Terminal-Stream") != "stream" ||
			r.Header.Get("X-CT0X-Terminal-Generation") != "3" || r.Header.Get("X-CT0X-Settings") != "" || r.Header.Get("X-Device-ID") != "" {
			t.Error("客户端未按终端窗口传递控制信息或允许伪造身份")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	v := open(t, &p)
	req := request(t, v, "POST", "api/v1/projects/p/channels/c/terminal-runs/run/input", "{}")
	req.Header.Set("X-CT0X-Terminal-Window", "window")
	req.Header.Set("X-CT0X-Terminal-Stream", "stream")
	req.Header.Set("X-CT0X-Terminal-Generation", "3")
	req.Header.Set("X-CT0X-Settings", "1")
	req.Header.Set("X-Device-ID", "fake")
	send(t, req, http.StatusNoContent)
}
