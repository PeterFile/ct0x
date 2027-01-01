package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"agentworkspace/client/shell"
	"github.com/egoist/mygo"
	"github.com/skip2/go-qrcode"
)

type testKeys map[string][]byte

func (k testKeys) Get(id string) ([]byte, error) { return k[id], nil }
func (k testKeys) Set(id string, value []byte, _ ...mygo.SecretOptions) error {
	if k == nil {
		return errors.New("不可用")
	}
	k[id] = bytes.Clone(value)
	return nil
}

func (k testKeys) Delete(id string) error { delete(k, id); return nil }

type testRoot struct {
	t    *testing.T
	key  ed25519.PrivateKey
	root *x509.Certificate
}

func makeRoot(t *testing.T) testRoot {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	r := testRoot{t: t, key: key}
	r.root = r.issue(pub, 0)
	return r
}

func (r testRoot) issue(pub any, usage x509.ExtKeyUsage) *x509.Certificate {
	r.t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1 + int64(usage)), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	if r.root == nil {
		template.IsCA = true
		template.BasicConstraintsValid = true
		template.KeyUsage |= x509.KeyUsageCertSign
		r.root = template
	} else {
		template.ExtKeyUsage = []x509.ExtKeyUsage{usage}
		if usage == x509.ExtKeyUsageServerAuth {
			template.DNSNames = []string{shell.ServerName}
		}
	}
	raw, err := x509.CreateCertificate(rand.Reader, template, r.root, pub, r.key)
	if err != nil {
		r.t.Error(err)
		return nil
	}
	cert, err := x509.ParseCertificate(raw)
	if err != nil {
		r.t.Error(err)
	}
	return cert
}

func (r testRoot) server(pair bool, fn http.HandlerFunc) *httptest.Server {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	s := httptest.NewUnstartedServer(fn)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{r.issue(pub, x509.ExtKeyUsageServerAuth).Raw}, PrivateKey: key}}}
	if !pair {
		s.TLS.ClientAuth = tls.RequireAndVerifyClientCert
		s.TLS.ClientCAs = x509.NewCertPool()
		s.TLS.ClientCAs.AddCert(r.root)
	}
	s.StartTLS()
	r.t.Cleanup(s.Close)
	return s
}

func (r testRoot) service(name string) *httptest.Server {
	return r.server(false, func(w http.ResponseWriter, req *http.Request) {
		if req.Host != shell.ServerName || req.Header.Get("Cookie") != "" || len(req.TLS.VerifiedChains) == 0 {
			r.t.Error("业务请求身份有误")
		}
		if req.URL.Path == "/_ct0x/path" && req.Method == http.MethodGet {
			http.NotFound(w, req)
			return
		}
		if req.URL.Path != "/api/v1/conversations" {
			r.t.Error("收到意外的业务请求")
		}
		io.WriteString(w, name)
	})
}

func (r testRoot) code(server *httptest.Server, confirm <-chan bool, seen chan<- string) invitation {
	ticket := rand.Text()
	endpoint := r.server(true, func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Ticket, Name string
			CSR          []byte
		}
		if req.URL.Path != "/pair" || req.Method != "POST" || req.Host != shell.ServerName || req.TLS.ServerName != shell.ServerName || json.NewDecoder(req.Body).Decode(&body) != nil || body.Ticket != ticket || body.Name != "我的手机" {
			r.t.Error("配对请求错误")
			return
		}
		mobile := runtime.GOOS == "ios" || runtime.GOOS == "android"
		if kind := req.Header.Get("X-CT0X-Device-Type"); mobile && kind != "mobile" || !mobile && kind != "computer" {
			r.t.Error("配对类型与设备不符")
		}
		csr, err := x509.ParseCertificateRequest(body.CSR)
		if err != nil || csr.CheckSignature() != nil || csr.Subject.CommonName != fingerprint([]byte(ticket)) || csr.PublicKeyAlgorithm != x509.Ed25519 {
			r.t.Error("设备未证明持有密钥")
			return
		}
		select {
		case seen <- fingerprint(csr.RawSubjectPublicKeyInfo):
		case <-req.Context().Done():
			return
		}
		select {
		case accepted := <-confirm:
			if !accepted {
				http.Error(w, "拒绝", 403)
				return
			}
			json.NewEncoder(w).Encode(map[string][]byte{"certificate": r.issue(csr.PublicKey, x509.ExtKeyUsageClientAuth).Raw})
		case <-req.Context().Done():
		}
	})
	return invitation{Version: 1, Root: r.root.Raw, Pair: endpoint.Listener.Addr().String(), Address: server.Listener.Addr().String(), Ticket: ticket}
}

type testWindows struct {
	next  chan *shell.View
	close func()
}

func (w *testWindows) show(view *shell.View, cancel context.CancelFunc) error {
	if w.close != nil {
		w.close()
	}
	w.close = func() { cancel(); view.Close() }
	w.next <- view
	return nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("等待测试回执超时")
		panic("unreachable")
	}
}

func loopback(address string) bool {
	addr, err := netip.ParseAddrPort(address)
	return err == nil && addr.Addr().IsLoopback()
}

func newTestClient(t *testing.T, dir string, keys testKeys, discover func(context.Context, []byte) ([]string, error)) (*testWindows, *shell.View) {
	windows := &testWindows{next: make(chan *shell.View, 1)}
	c := &client{
		dir: dir, keys: keys, assets: fstest.MapFS{"index.html": {Data: []byte("<head></head>")}},
		links: network{valid: loopback, discover: discover}, decode: decodeCode, show: windows.show,
	}
	if err := c.restore(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.close() })
	return windows, receive(t, windows.next)
}

func call(t *testing.T, v *shell.View, path string, data []byte, want int) []byte {
	t.Helper()
	method := "GET"
	if data != nil {
		method = "POST"
	}
	req, _ := http.NewRequest(method, v.URL()+path, bytes.NewReader(data))
	req.AddCookie(v.Cookie())
	req.Header.Set("Origin", strings.TrimSuffix(v.URL(), "/"))
	req.Header.Set("X-Device-Name", url.PathEscape("我的手机"))
	req.Header.Set("Content-Type", "image/png")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal("无法访问受保护的回环服务")
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s 状态码 %d，预期 %d", path, resp.StatusCode, want)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal("响应丢失")
	}
	return body
}

const controlPath = "_client/control/"

func current(t *testing.T, v *shell.View) status {
	var s status
	if json.Unmarshal(call(t, v, controlPath+"status", nil, 200), &s) != nil {
		t.Fatal("状态无效")
	}
	return s
}

func encode(t *testing.T, value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (r testRoot) submit(v *shell.View, server *httptest.Server) chan bool {
	t := r.t
	seen := make(chan string, 1)
	accept := make(chan bool, 1)
	code := r.code(server, accept, seen)
	img, err := qrcode.Encode(string(encode(t, code)), qrcode.Medium, 720)
	if err != nil {
		t.Fatal(err)
	}
	call(t, v, controlPath+"import", img, 202)
	id := receive(t, seen)
	s := current(t, v)
	if s.Pending == nil || s.Pending.ID != id || s.Pending.Name != "我的手机" || bytes.Contains(encode(t, s), []byte(code.Ticket)) {
		t.Fatal("未正确显示批准前的公钥指纹和名称")
	}
	call(t, v, controlPath+"import", img, 409)
	return accept
}

func TestPairingSwitchAndRestore(t *testing.T) {
	dir := t.TempDir()
	keys := testKeys{}
	a, b := makeRoot(t), makeRoot(t)
	first := a.service("甲")
	second := b.service("乙")
	noDiscovery := func(context.Context, []byte) ([]string, error) {
		t.Error("未优先使用上次验证的地址")
		return nil, unreachable
	}
	w, v := newTestClient(t, dir, keys, noDiscovery)
	call(t, v, controlPath+"import", []byte("无效"), 400)
	cancel := a.submit(v, first)
	call(t, v, controlPath+"cancel", []byte{}, 204)
	cancel <- true
	if current(t, v).Pending != nil {
		t.Fatal("取消后仍在等待")
	}
	call(t, v, "api/v1/conversations", nil, 404)
	a.submit(v, first) <- true
	paired := receive(t, w.next)
	id := current(t, paired).Active
	if id != fingerprint(a.root.Raw) || len(keys) != 1 || string(call(t, paired, "api/v1/conversations", nil, 200)) != "甲" {
		t.Fatal("申请未生效")
	}
	b.submit(paired, second) <- true
	other := receive(t, w.next)
	s := current(t, other)
	if s.Active != fingerprint(b.root.Raw) || len(s.Hosts) != 2 || string(call(t, other, "api/v1/conversations", nil, 200)) != "乙" {
		t.Fatal("第二台主机未生效")
	}
	call(t, other, controlPath+"switch", encode(t, map[string]string{"id": id}), 204)
	back := receive(t, w.next)
	if back.URL() == other.URL() || back.Cookie().Value == other.Cookie().Value || string(call(t, back, "api/v1/conversations", nil, 200)) != "甲" {
		t.Fatal("切换后身份有误")
	}
	if resp, err := http.Get(other.URL()); err == nil {
		resp.Body.Close()
		t.Fatal("旧端口仍在监听")
	}
	public, _ := os.ReadFile(filepath.Join(dir, "hosts.json"))
	for _, seed := range keys {
		if bytes.Contains(public, seed) || bytes.Contains(public, []byte(base64.StdEncoding.EncodeToString(seed))) || bytes.Contains(encode(t, current(t, back)), []byte(base64.StdEncoding.EncodeToString(seed))) {
			t.Fatal("密钥出现在安全存储之外")
		}
	}
	w.close()
	first.Close()
	moved := a.service("重启")
	w2, restarted := newTestClient(t, dir, keys, func(_ context.Context, root []byte) ([]string, error) {
		if !bytes.Equal(root, a.root.Raw) {
			t.Error("查找了其他主机")
		}
		return []string{"192.0.2.1:80", second.Listener.Addr().String(), moved.Listener.Addr().String()}, nil
	})
	if current(t, restarted).Active != id || string(call(t, restarted, "api/v1/conversations", nil, 200)) != "重启" {
		t.Fatal("发现地址后未恢复同一主机")
	}
	w2.close()
	_, last := newTestClient(t, dir, keys, noDiscovery)
	if string(call(t, last, "api/v1/conversations", nil, 200)) != "重启" {
		t.Fatal("新地址未持久化")
	}
}

func TestPairingRefusesForeignOrUntrustedHost(t *testing.T) {
	a, b := makeRoot(t), makeRoot(t)
	n := network{valid: loopback}
	server := a.service("甲")
	wrong := b.server(true, func(http.ResponseWriter, *http.Request) { t.Error("向其他主机泄露了配对票") })
	code := invitation{Version: 1, Root: a.root.Raw, Pair: wrong.Listener.Addr().String(), Address: server.Listener.Addr().String(), Ticket: rand.Text()}
	e, err := n.prepare(string(encode(t, code)), "我的手机")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.enroll(t.Context(), e); err == nil {
		t.Fatal("接受了冒充主机的配对口")
	}
	for _, name := range []string{"", strings.Repeat("机", 65), "伪造\u202e名称"} {
		if _, err := n.prepare(string(encode(t, code)), name); err == nil {
			t.Fatal("接受无效名称")
		}
	}
	code.Address = "192.0.2.1:80"
	if _, err := n.prepare(string(encode(t, code)), "电脑"); err == nil {
		t.Fatal("允许指定外部地址")
	}
}

func TestPairingSecretsUnavailable(t *testing.T) {
	a := makeRoot(t)
	server := a.service("甲")
	accept := make(chan bool, 1)
	accept <- true
	code := a.code(server, accept, make(chan string, 1))
	c := &client{dir: t.TempDir(), keys: testKeys(nil), links: network{valid: loopback}, assets: fstest.MapFS{"index.html": {Data: []byte("<head></head>")}}, book: registry{Hosts: map[string]host{}}}
	e, err := c.links.prepare(string(encode(t, code)), "我的手机")
	if err != nil {
		t.Fatal(err)
	}
	h, err := c.links.enroll(t.Context(), e)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.open(t.Context(), h, e.private); err == nil {
		t.Fatal("安全存储不可用时仍使用配对身份")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "hosts.json")); !os.IsNotExist(err) {
		t.Fatal("保存了无法恢复的身份")
	}
	if err := os.WriteFile(filepath.Join(c.dir, "hosts.json"), encode(t, registry{Active: fingerprint(h.Root), Hosts: map[string]host{fingerprint(h.Root): h}}), 0600); err != nil {
		t.Fatal(err)
	}
	_, v := newTestClient(t, c.dir, nil, nil)
	if s := current(t, v); s.Active != "" || s.Error == "" {
		t.Fatal("安全存储缺失时没有提供重新配对")
	}
	call(t, v, "api/v1/conversations", nil, 404)
}

func TestPairingDamagedRecordAndRejection(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hosts.json"), []byte(`{"active":"missing","hosts":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	keys := testKeys{}
	w, v := newTestClient(t, dir, keys, nil)
	if s := current(t, v); s.Active != "" || s.Error == "" {
		t.Fatal("主机记录损坏后仍显示已连接")
	}
	a := makeRoot(t)
	first := a.service("甲")
	a.submit(v, first) <- false
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		s := current(t, v)
		if s.Pending == nil {
			if s.Error == "" || s.Active != "" || len(keys) > 0 {
				t.Fatal("拒绝后未回到可重新配对状态")
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("未收到主机拒绝回执")
		case <-time.After(10 * time.Millisecond):
		}
	}
	a.submit(v, first) <- true
	paired := receive(t, w.next)
	if s := current(t, paired); s.Error != "" || s.Active != fingerprint(a.root.Raw) || len(keys) != 1 {
		t.Fatal("拒绝后未能重新配对")
	}
}

func TestPairingDeadlineClearsPending(t *testing.T) {
	c := &client{links: network{valid: loopback}}
	s, closeView := c.newControl(host{})
	defer closeView()
	ctx, cancel := context.WithDeadline(s.life, time.Now().Add(-time.Second))
	defer cancel()
	r := makeRoot(t)
	code := invitation{Version: 1, Root: r.root.Raw, Pair: "127.0.0.1:12345", Address: "127.0.0.1:12346", Ticket: rand.Text()}
	e, err := c.links.prepare(string(encode(t, code)), "我的手机")
	if err != nil {
		t.Fatal(err)
	}
	s.busy = &operation{cancel: cancel, pending: &e.device}
	s.complete(ctx, s.busy, e, host{})
	if state := s.status(); state.Pending != nil || !strings.Contains(state.Error, "过期") {
		t.Fatal("申请超时后未清理待确认状态")
	}
}
