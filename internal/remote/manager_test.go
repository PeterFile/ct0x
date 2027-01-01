package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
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
	"time"

	"agentworkspace/internal/remote/lan"
	"github.com/zalando/go-keyring"
)

type discovery struct{ active *atomic.Int64 }

func (d discovery) Close() error {
	d.active.Add(-1)
	return nil
}

type fixture struct {
	*Manager
	teamHostID            string
	t                     *testing.T
	dir                   string
	network               network
	active, starts, reads atomic.Int64
	canceled              chan string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	return setupHost(t, "")
}

func setupHost(t *testing.T, teamHostID string) *fixture {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	f := &fixture{t: t, dir: t.TempDir(), teamHostID: teamHostID, canceled: make(chan string, 4)}
	f.network = network{
		interfaces: func() ([]lan.Interface, error) { return []lan.Interface{{Name: "test", Address: "127.0.0.1"}}, nil },
		listen: func(link lan.Interface, port uint16) (net.Listener, error) {
			f.starts.Add(1)
			return net.Listen("tcp4", fmt.Sprintf("%s:%d", link.Address, port))
		},
		advertise: func(lan.Interface, string, []byte) (io.Closer, error) {
			f.active.Add(1)
			return discovery{&f.active}, nil
		},
	}
	f.restart()
	return f
}

func (f *fixture) restart() {
	if f.Manager != nil {
		f.Close()
	}
	m := open(f.dir, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := DeviceID(r.Context())
		if id == "" || r.TLS.DidResume {
			f.t.Error("请求缺少身份或恢复了 TLS 会话")
		}
		f.reads.Add(1)
		if WorkspaceAccess(r.Context()) {
			id += ":workspace"
		}
		io.WriteString(w, id)
		if r.URL.Path == "/stream" {
			http.NewResponseController(w).Flush()
			<-r.Context().Done()
			f.canceled <- id
		}
	}), f.network, f.teamHostID)
	f.Manager = m
	f.snapshot()
	f.t.Cleanup(func() { m.Close() })
}

func (f *fixture) call(in command, want int) []byte {
	f.t.Helper()
	method := "POST"
	if in.Action == "" {
		method = "GET"
	}
	body, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	f.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/remote", bytes.NewReader(body)))
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("%s 返回 %d，预期 %d", in.Action, w.Code, want)
	}
	return w.Body.Bytes()
}

func (f *fixture) snapshot() status {
	f.t.Helper()
	var s status
	b := f.call(command{}, 200)
	if err := json.Unmarshal(b, &s); err != nil || bytes.Contains(b, []byte("ticket")) || bytes.Contains(b, []byte("data:image")) {
		f.t.Fatal("无效的状态响应")
	}
	return s
}

func (f *fixture) enable() {
	f.t.Helper()
	f.call(command{Action: "enable", Interface: "test"}, 204)
	if !f.snapshot().Enabled || f.active.Load() != 1 {
		f.t.Fatal("未开启远程访问")
	}
}

func (f *fixture) scan() code {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	ticket := rand.Text()
	if _, err := f.begin(ticket); err != nil {
		f.t.Fatal(err)
	}
	return code{1, f.state.Root, f.invite.endpoint.Addr().String(), f.host.api.Addr().String(), ticket}
}

func (f *fixture) awaitPending() command {
	f.t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		s := f.snapshot()
		if s.Pending != nil {
			if s.Pending.Name != "测试手机" || s.InvitationID == "" || s.ExpiresAt == "" {
				f.t.Fatal("未显示设备与邀请信息")
			}
			return command{Action: "approve", ID: s.Pending.ID, InvitationID: s.InvitationID}
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.t.Fatal("配对申请未送达")
	return command{}
}

func client(t *testing.T, root []byte, addr string, device *tls.Certificate) *http.Client {
	t.Helper()
	cert, err := x509.ParseCertificate(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &tls.Config{ServerName: serverName, RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS13, ClientSessionCache: tls.NewLRUClientSessionCache(2)}
	cfg.RootCAs.AddCert(cert)
	if device != nil {
		cfg.Certificates = []tls.Certificate{*device}
	}
	tr := &http.Transport{TLSClientConfig: cfg, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 8 * time.Second}
}

type handset struct {
	key ed25519.PrivateKey
	id  string
}

func phone(t *testing.T) handset {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return handset{key, digest(der)}
}

func (h handset) request(t *testing.T, c code) application {
	t.Helper()
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: digest([]byte(c.Ticket))}}, h.key)
	if err != nil {
		t.Fatal(err)
	}
	return application{Name: "测试手机", Ticket: c.Ticket, CSR: csr}
}

type result struct {
	status      int
	certificate []byte
}

func submit(t *testing.T, c code, in application) <-chan result {
	t.Helper()
	return submitDevice(t, c, in, "", 8*time.Second)
}

func submitDevice(t *testing.T, c code, in application, kind string, timeout time.Duration) <-chan result {
	t.Helper()
	cl := client(t, c.Root, c.Pair, nil)
	cl.Timeout = timeout
	ch := make(chan result, 1)
	body, _ := json.Marshal(in)
	req, err := http.NewRequest("POST", "https://"+serverName+"/pair", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if kind != "" {
		req.Header.Set("X-CT0X-Device-Type", kind)
	}
	go func() {
		res, err := cl.Do(req)
		if err != nil {
			ch <- result{}
			return
		}
		defer res.Body.Close()
		var v struct{ Certificate []byte }
		json.NewDecoder(res.Body).Decode(&v)
		ch <- result{res.StatusCode, v.Certificate}
	}()
	return ch
}

func (f *fixture) approve(h handset) tls.Certificate {
	f.t.Helper()
	return f.approveAs(h, "approve")
}

func (f *fixture) approveAs(h handset, action string) tls.Certificate {
	f.t.Helper()
	c := f.scan()
	reply := submit(f.t, c, h.request(f.t, c))
	cmd := f.awaitPending()
	if cmd.ID != h.id {
		f.t.Fatal("申请指纹错误")
	}
	cmd.Action = action
	f.call(cmd, 204)
	r := <-reply
	if r.status != 200 || len(r.certificate) == 0 {
		f.t.Fatal("未签证")
	}
	return tls.Certificate{Certificate: [][]byte{r.certificate}, PrivateKey: h.key}
}

func read(t *testing.T, cl *http.Client, expected string) {
	t.Helper()
	res, err := cl.Get("https://" + serverName + "/data")
	if err != nil {
		if expected == "" {
			return
		}
		t.Fatal("已配对设备无法访问")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if expected == "" || err != nil || res.StatusCode != 200 || string(b) != expected {
		t.Fatalf("设备访问与登记不一致，状态 %d", res.StatusCode)
	}
}

func TestRemoteSwitch(t *testing.T) {
	f := setup(t)
	if f.snapshot().Enabled || f.active.Load() != 0 || f.starts.Load() != 0 {
		t.Fatal("默认开启了远程访问")
	}
	f.call(command{Action: "invite"}, 409)
	f.call(command{Action: "enable", Interface: "missing"}, 409)
	f.enable()
	f.call(command{Action: "enable", Interface: "test"}, 204)
	if f.starts.Load() != 1 {
		t.Fatal("重复启用")
	}
	var qr map[string]string
	if json.Unmarshal(f.call(command{Action: "invite"}, 200), &qr) != nil || !strings.HasPrefix(qr["qr"], "data:image/png;base64,iVBOR") || qr["invitation_id"] == "" || qr["expires_at"] == "" {
		t.Fatal("未返回二维码及期限")
	}
	f.call(command{Action: "invite"}, 409)
	f.call(command{Action: "cancel", InvitationID: qr["invitation_id"]}, 204)
	c := f.scan()
	f.call(command{Action: "disable"}, 204)
	for _, addr := range []string{c.Address, c.Pair} {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			t.Fatal("关闭后端口仍开放")
		}
	}
	f.restart()
	if f.snapshot().Enabled || f.active.Load() != 0 || f.starts.Load() != 3 {
		t.Fatal("关闭后仍然发现或启动监听")
	}
}

func TestPairingProofAndRace(t *testing.T) {
	f := setup(t)
	f.enable()
	a, b := phone(t), phone(t)
	c := f.scan()
	if res, err := client(t, c.Root, c.Pair, nil).Get("https://" + serverName + "/api/v1/conversations"); err != nil || res.StatusCode != 403 {
		t.Fatal("配对口没有拒绝业务")
	} else {
		res.Body.Close()
	}
	bad := a.request(t, c)
	bad.CSR[len(bad.CSR)-1] ^= 1
	if (<-submit(t, c, bad)).status != 403 {
		t.Fatal("未拒绝无效签名")
	}
	wrong := c
	wrong.Ticket = rand.Text()
	stale := a.request(t, wrong)
	stale.Ticket = c.Ticket
	if (<-submit(t, c, stale)).status != 403 || (<-submit(t, c, b.request(t, wrong))).status != 403 {
		t.Fatal("未拒绝错误票据或旧签名")
	}
	first := submit(t, c, a.request(t, c))
	second := submit(t, c, b.request(t, c))
	cmd := f.awaitPending()
	if cmd.ID == b.id {
		a, b = b, a
		first, second = second, first
	}
	if cmd.ID != a.id || (<-second).status != 403 {
		t.Fatal("同名竞争未锁定首个公钥")
	}
	f.call(command{Action: "approve", ID: b.id, InvitationID: cmd.InvitationID}, 409)
	f.call(command{Action: "approve", ID: a.id, InvitationID: rand.Text()}, 409)
	f.call(command{Action: "reject", ID: a.id, InvitationID: cmd.InvitationID}, 204)
	if (<-first).status != 403 || len(f.snapshot().Devices) != 0 || (<-submit(t, c, a.request(t, c))).status == 200 {
		t.Fatal("拒绝后仍然授予访问")
	}
	f.approve(a)
	f.call(cmd, 409)
	if len(f.snapshot().Devices) != 1 {
		t.Fatal("拒绝后重新扫码未成功")
	}
}

func TestPairingExpiry(t *testing.T) {
	f := setup(t)
	f.enable()
	h := phone(t)
	c := f.scan()
	reply := submit(t, c, h.request(t, c))
	cmd := f.awaitPending()
	f.mu.Lock()
	f.invite.expires = time.Now().Add(-time.Second)
	f.mu.Unlock()
	f.call(cmd, 409)
	if (<-reply).status != 403 || f.snapshot().Pending != nil {
		t.Fatal("过期仍然签证")
	}
	c = f.scan()
	f.mu.Lock()
	f.invite.timer.Reset(time.Millisecond)
	f.mu.Unlock()
	until := time.Now().Add(time.Second)
	for f.snapshot().InvitationID != "" && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if f.snapshot().InvitationID != "" || (<-submit(t, c, h.request(t, c))).status == 200 {
		t.Fatal("过期仍能申请")
	}
}

func TestRemoteRevoke(t *testing.T) {
	f := setup(t)
	f.enable()
	a, b := phone(t), phone(t)
	certA, certB := f.approve(a), f.approve(b)
	addr := f.host.api.Addr().String()
	root := f.state.Root
	old := client(t, root, addr, &certA)
	good := client(t, root, addr, &certB)
	read(t, client(t, root, addr, nil), "")
	other, err := hostIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	read(t, client(t, other.root.Raw, addr, &certA), "")
	read(t, old, a.id)
	read(t, old, a.id)
	read(t, good, b.id)
	if f.reads.Load() != 3 || len(f.snapshot().Devices) != 2 || f.snapshot().Devices[0].LastSeen == "" {
		t.Fatal("设备列表或授权错误")
	}
	var streams []*http.Response
	for range 2 {
		res, err := client(t, root, addr, &certA).Get("https://" + serverName + "/stream")
		if err != nil {
			t.Fatal("流未启动")
		}
		b := make([]byte, len(a.id))
		if _, err := io.ReadFull(res.Body, b); err != nil || string(b) != a.id {
			t.Fatal("首帧错误")
		}
		streams = append(streams, res)
	}
	f.call(command{Action: "remove", ID: a.id}, 204)
	for _, res := range streams {
		select {
		case id := <-f.canceled:
			if id != a.id {
				t.Fatal("误断其他设备")
			}
		case <-time.After(time.Second):
			t.Fatal("服务端流未取消")
		}
		if n, err := res.Body.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Fatal("吊销后仍有流数据")
		}
		res.Body.Close()
	}
	read(t, old, "")
	read(t, client(t, root, addr, &certA), "")
	read(t, good, b.id)
	if f.reads.Load() != 6 {
		t.Fatal("吊销后仍进入业务处理器")
	}
	f.restart()
	addr = f.host.api.Addr().String()
	read(t, client(t, root, addr, &certA), "")
	read(t, client(t, root, addr, &certB), b.id)
	c := f.scan()
	if (<-submit(t, c, a.request(t, c))).status != 403 || (<-submit(t, c, b.request(t, c))).status != 403 {
		t.Fatal("重复登记了曾用公钥")
	}
	f.call(command{Action: "disable"}, 204)
	f.call(command{Action: "remove", ID: b.id}, 204)
	f.enable()
	read(t, client(t, root, f.host.api.Addr().String(), &certB), "")
}

func TestRemoteStorageFailure(t *testing.T) {
	f := setup(t)
	keyring.MockInitWithError(errors.New("unavailable"))
	f.call(command{Action: "enable", Interface: "test"}, 409)
	if f.active.Load() != 0 || f.snapshot().Enabled {
		t.Fatal("安全存储不可用时仍开启")
	}
	keyring.MockInit()
	f.enable()
	f.Close()
	keyring.MockInit()
	f.restart()
	if f.snapshot().Enabled || f.snapshot().Error == "" || f.active.Load() != 0 {
		t.Fatal("钥匙丢失后自动创建了新身份")
	}
	if err := os.WriteFile(filepath.Join(f.dir, "remote", "devices.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.call(command{Action: "enable", Interface: "test"}, 409)
	if f.snapshot().Enabled || f.snapshot().Error == "" {
		t.Fatal("损坏登记被自动覆盖")
	}
}

func TestRevokeDuringHandshake(t *testing.T) {
	f := setup(t)
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	addr := f.host.api.Addr().String()
	cl := client(t, f.state.Root, addr, &cert)
	cfg := cl.Transport.(*http.Transport).TLSClientConfig
	ready, resume := make(chan struct{}), make(chan struct{})
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		close(ready)
		<-resume
		return &cert, nil
	}
	result := make(chan error, 1)
	go func() {
		res, err := cl.Get("https://" + serverName + "/data")
		if err == nil {
			res.Body.Close()
		}
		result <- err
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		close(resume)
		t.Fatal("未开始握手")
	}
	f.call(command{Action: "remove", ID: h.id}, 204)
	close(resume)
	if <-result == nil || f.reads.Load() != 0 {
		t.Fatal("握手期间移除后仍进入业务")
	}
}

func TestRemoteCloseDrainsBusiness(t *testing.T) {
	f := setup(t)
	waiting, release := make(chan struct{}), make(chan struct{})
	f.business = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).Flush()
		<-r.Context().Done()
		close(waiting)
		<-release
	})
	f.enable()
	cert := f.approve(phone(t))
	addr := f.host.api.Addr().String()
	cl := client(t, f.state.Root, addr, &cert)
	res, err := cl.Get("https://" + serverName + "/data")
	if err != nil {
		close(release)
		t.Fatal("业务请求失败")
	}
	defer res.Body.Close()
	done := make(chan struct{})
	go func() {
		f.Close()
		close(done)
	}()
	select {
	case <-waiting:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("未通知业务取消")
	}
	select {
	case <-done:
		close(release)
		t.Fatal("未等待业务结束")
	default:
		close(release)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("未完成关闭")
	}
}

func TestRemoteAddressChange(t *testing.T) {
	f := setup(t)
	var current atomic.Value
	link := func(name, addr string, mask int) lan.Interface {
		return lan.Interface{Name: name, Address: addr, Prefix: netip.PrefixFrom(netip.MustParseAddr(addr), mask)}
	}
	current.Store(link("test", "192.168.1.2", 24))
	var probes atomic.Int64
	f.Manager.network.interfaces = func() ([]lan.Interface, error) {
		probes.Add(1)
		return []lan.Interface{current.Load().(lan.Interface)}, nil
	}
	f.Manager.network.listen = func(iface lan.Interface, _ uint16) (net.Listener, error) {
		if iface.Name != "test" {
			t.Error("自动切换到了其他接口")
		}
		return f.network.listen(lan.Interface{Address: "127.0.0.1"}, 0)
	}
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	c := f.scan()
	res, err := client(t, c.Root, c.Address, &cert).Get("https://" + serverName + "/stream")
	if err != nil {
		t.Fatal("无法建立旧连接")
	}
	defer res.Body.Close()
	change := func(next lan.Interface, ready bool) {
		t.Helper()
		current.Store(next)
		f.mu.Lock()
		f.monitor.Reset(0)
		f.mu.Unlock()
		until := time.Now().Add(5 * time.Second)
		for time.Now().Before(until) {
			f.mu.Lock()
			match := f.host == nil && !ready || f.host != nil && ready && f.host.iface == next
			f.mu.Unlock()
			if match {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("未跟随已选接口的可用地址")
	}
	change(link("test", "192.168.1.2", 25), true)
	select {
	case id := <-f.canceled:
		if id != h.id {
			t.Fatal("旧连接身份错误")
		}
	case <-time.After(time.Second):
		t.Fatal("旧连接未断开")
	}
	if f.snapshot().InvitationID != "" || f.active.Load() != 1 {
		t.Fatal("旧邀请或发现未清理")
	}
	read(t, client(t, c.Root, f.host.api.Addr().String(), &cert), h.id)
	change(link("test", "192.168.1.3", 25), true)
	read(t, client(t, c.Root, f.host.api.Addr().String(), &cert), h.id)
	change(link("other", "192.168.1.3", 25), false)
	s := f.snapshot()
	if !s.Enabled || s.Error == "" || f.active.Load() != 0 {
		t.Fatal("接口丢失后未暂停")
	}
	f.call(command{Action: "enable", Interface: "other"}, 409)
	change(link("test", "192.168.1.4", 25), true)
	read(t, client(t, c.Root, f.host.api.Addr().String(), &cert), h.id)
	change(link("other", "192.168.1.4", 25), false)
	f.call(command{Action: "disable"}, 204)
	current.Store(lan.Interface{Name: "test", Address: "192.168.1.5"})
	checks := probes.Load()
	time.Sleep(2100 * time.Millisecond)
	if probes.Load() != checks || f.active.Load() != 0 {
		t.Fatal("关闭后仍在探测")
	}
	f.restart()
	if f.snapshot().Enabled || f.active.Load() != 0 {
		t.Fatal("关闭后重新开启了远程访问")
	}
}

func TestRemoteWorkspaceGrant(t *testing.T) {
	f := setup(t)
	f.enable()
	reader, writer := phone(t), phone(t)
	first := f.approve(reader)
	second := f.approveAs(writer, "approve_workspace")
	for range 2 {
		addr := f.host.api.Addr().String()
		read(t, client(t, f.state.Root, addr, &first), reader.id)
		read(t, client(t, f.state.Root, addr, &second), writer.id+":workspace")
		f.restart()
	}
}

type terminalRecorder struct {
	enabled bool
	revoked string
}

func (r *terminalRecorder) RemoteTerminalControl() bool         { return r.enabled }
func (r *terminalRecorder) SetRemoteTerminalControl(allow bool) { r.enabled = allow }
func (r *terminalRecorder) RevokeTerminalDevice(id string)      { r.revoked = id }

func TestRemoteTerminalPermission(t *testing.T) {
	f := setup(t)
	controls := &terminalRecorder{}
	f.terminals = controls
	f.call(command{Action: "allow_terminal"}, 409)
	f.enable()
	device := phone(t)
	f.approveAs(device, "approve_workspace")
	if f.snapshot().TerminalControl {
		t.Fatal("配对自动允许了终端控制")
	}
	f.call(command{Action: "allow_terminal"}, 204)
	if !f.snapshot().TerminalControl {
		t.Fatal("主机未能开启终端控制")
	}
	f.call(command{Action: "deny_terminal"}, 204)
	if controls.enabled || len(f.snapshot().Devices) != 1 {
		t.Fatal("撤销控制未生效或误删配对")
	}
	f.call(command{Action: "allow_terminal"}, 204)
	f.call(command{Action: "remove", ID: device.id}, 204)
	if controls.revoked != device.id {
		t.Fatal("移除设备未同步撤销该设备控制")
	}
	f.call(command{Action: "disable"}, 204)
	f.enable()
	if controls.enabled || f.snapshot().TerminalControl {
		t.Fatal("重开局域网自动恢复了终端控制")
	}
}

func TestDisconnectPreservesPairingAcrossPaths(t *testing.T) {
	f, started := publicFixture(t)
	controls := &terminalRecorder{}
	f.terminals = controls
	f.enable()
	a, b := phone(t), phone(t)
	first, second := f.approveAs(a, "approve_workspace"), f.approve(b)
	f.call(command{Action: "allow_terminal"}, 204)
	f.call(publicCommand(), 204)
	addr := nextListener(t, started).Addr().String()
	lanAddr := f.host.api.Addr().String()
	other := client(t, f.state.Root, lanAddr, &second)
	read(t, other, b.id)
	var streams []*http.Response
	for _, target := range []string{lanAddr, addr} {
		res, err := client(t, f.state.Root, target, &first).Get("https://" + serverName + "/stream")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		streams = append(streams, res)
	}
	if devices := f.snapshot().Devices; len(devices) != 2 || !devices[0].Connected || !devices[1].Connected {
		t.Fatal("未显示已连接的设备")
	}
	f.call(command{Action: "disconnect", ID: "unknown"}, 409)
	f.call(command{Action: "disconnect", ID: a.id}, 204)
	for range streams {
		select {
		case id := <-f.canceled:
			if id != a.id+":workspace" {
				t.Fatal("断开了其他设备")
			}
		case <-time.After(time.Second):
			t.Fatal("设备仍在收取业务数据")
		}
	}
	s := f.snapshot()
	if len(s.Devices) != 2 || controls.revoked != a.id || !s.TerminalControl || !s.Public.Enabled {
		t.Fatal("断开未撤销本机控制或影响其他配置")
	}
	for _, item := range s.Devices {
		if item.Connected != (item.ID == b.id) || item.Workspace != (item.ID == a.id) {
			t.Fatal("设备状态与现有授权不符")
		}
	}
	read(t, other, b.id)
	read(t, client(t, f.state.Root, addr, &first), a.id+":workspace")
	f.restart()
	read(t, client(t, f.state.Root, f.host.api.Addr().String(), &first), a.id+":workspace")
}

func TestPairingDeviceTypeIsOptionalDisplayData(t *testing.T) {
	f := setup(t)
	f.enable()
	for _, kind := range []string{"mobile", "computer", "", "unknown"} {
		h, c := phone(t), f.scan()
		reply := submitDevice(t, c, h.request(t, c), kind, 8*time.Second)
		f.call(f.awaitPending(), 204)
		if (<-reply).status != 200 {
			t.Fatal("配对失败")
		}
		if kind == "unknown" {
			kind = ""
		}
		f.restart()
		devices := f.snapshot().Devices
		if len(devices) != 1 || devices[0].Kind != kind || devices[0].Workspace || devices[0].Connected {
			t.Fatal("设备类型、默认权限或连接状态错误")
		}
		f.call(command{Action: "remove", ID: h.id}, 204)
	}
}

func PendingBrowserDevice(t *testing.T) (*Manager, func()) {
	t.Helper()
	f := setup(t)
	f.enable()
	h, c := phone(t), f.scan()
	reply := submitDevice(t, c, h.request(t, c), "mobile", pairLifetime)
	f.awaitPending()
	return f.Manager, func() {
		result := <-reply
		if result.status != 200 || len(result.certificate) == 0 {
			t.Fatal("浏览器批准后未收到证书")
		}
		s := f.snapshot()
		if !s.Enabled || s.InvitationID != "" || len(s.Devices) != 0 || s.TerminalControl || s.Public.Enabled {
			t.Fatal("撤销后保留了授权或邀请")
		}
		cert := tls.Certificate{Certificate: [][]byte{result.certificate}, PrivateKey: h.key}
		read(t, client(t, c.Root, c.Address, &cert), "")
		if f.reads.Load() != 0 {
			t.Fatal("已撤销设备仍能访问")
		}
	}
}
