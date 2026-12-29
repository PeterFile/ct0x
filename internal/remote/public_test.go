package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/remote/lan"
	"agentworkspace/internal/remote/mesh"
	"github.com/zalando/go-keyring"
)

func publicCommand() command {
	return command{Action: "enable_public", Acknowledge: true, Bootstrap: "tcp://8.8.8.8:11010", STUN: "1.1.1.1:3478"}
}

func publicFixture(t *testing.T) (*fixture, <-chan net.Listener) {
	t.Helper()
	f := setup(t)
	started := make(chan net.Listener, 8)
	f.network.direct = func(ctx context.Context, g mesh.Grant) (net.Listener, error) {
		if mesh.Validate(g) != nil || g.Address != mesh.HostIP {
			t.Error("主机组网配置无效")
			return nil, errors.New("配置无效")
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err == nil {
			select {
			case started <- ln:
			case <-ctx.Done():
				ln.Close()
				return nil, ctx.Err()
			}
		}
		return ln, err
	}
	f.Manager.network.direct = f.network.direct
	return f, started
}

func nextListener(t *testing.T, started <-chan net.Listener) net.Listener {
	t.Helper()
	select {
	case ln := <-started:
		return ln
	case <-time.After(5 * time.Second):
		t.Fatal("公网业务口未启动")
		return nil
	}
}

func getProbe(t *testing.T, c *http.Client, path string, out any) {
	t.Helper()
	res, err := c.Get("https://" + serverName + "/_ct0x/" + path)
	if err != nil {
		t.Fatal("设备探活失败")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(res.Body).Decode(out) != nil {
		t.Fatalf("设备响应无效，状态 %d", res.StatusCode)
	}
}

func checkPath(t *testing.T, c *http.Client, path, epoch string) {
	t.Helper()
	var data map[string]string
	getProbe(t, c, "path", &data)
	value, ok := data["epoch"]
	if len(data) != 2 || data["path"] != path || !ok || value != epoch {
		t.Fatal("探活未返回实际入口和当前代次")
	}
}

func TestPublicSwitch(t *testing.T) {
	f, started := publicFixture(t)
	enable := publicCommand()
	f.call(enable, 409)
	f.enable()
	unconfirmed := enable
	unconfirmed.Acknowledge = false
	f.call(unconfirmed, 409)
	bad := enable
	bad.Bootstrap = "tcp://127.0.0.1:11010"
	f.call(bad, 409)
	if f.snapshot().Public.Enabled || len(started) != 0 {
		t.Fatal("未获得授权就启动公网")
	}
	a, b := phone(t), phone(t)
	first, second := f.approve(a), f.approve(b)
	root, addr := f.state.Root, f.host.api.Addr().String()
	local := client(t, root, addr, &first)
	checkPath(t, local, "lan", "")
	var off mesh.Grant
	getProbe(t, local, "network", &off)
	if off != (mesh.Grant{}) {
		t.Fatal("公网关闭时仍在分发凭据")
	}
	f.call(enable, 204)
	direct := client(t, root, nextListener(t, started).Addr().String(), &first)
	var g, other mesh.Grant
	getProbe(t, local, "network", &g)
	getProbe(t, client(t, root, addr, &second), "network", &other)
	if mesh.Validate(g) != nil || mesh.Validate(other) != nil || g.Address == mesh.HostIP || other.Address == mesh.HostIP || other.Address == g.Address {
		t.Fatal("设备没有分配独立的有效地址")
	}
	other.Address = g.Address
	if g != other || g.Bootstrap != enable.Bootstrap || g.STUN != enable.STUN {
		t.Fatal("两台设备未加入同一网络")
	}
	f.call(enable, 204)
	checkPath(t, local, "lan", g.Epoch)
	checkPath(t, direct, "direct", g.Epoch)
	s := f.snapshot()
	if !s.Public.Enabled || s.Public.Bootstrap != enable.Bootstrap || s.Public.STUN != enable.STUN || s.Public.Error != "" || s.InvitationID != "" || len(started) != 0 {
		t.Fatal("重复启用更改了配置或启动了配对")
	}
	disk, err := os.ReadFile(f.file)
	if err != nil {
		t.Fatal(err)
	}
	for _, buf := range [][]byte{disk, f.call(command{}, 200)} {
		if bytes.Contains(buf, []byte(g.Secret)) || bytes.Contains(buf, []byte(g.Name)) {
			t.Fatal("明文配置或管理接口包含组网凭据")
		}
	}
	f.restart()
	read(t, direct, "")
	direct = client(t, root, nextListener(t, started).Addr().String(), &first)
	local = client(t, root, f.host.api.Addr().String(), &first)
	getProbe(t, local, "network", &other)
	if other != g {
		t.Fatal("重启改变了组网配置")
	}
	checkPath(t, direct, "direct", g.Epoch)
	enable.Bootstrap = "tcp://8.8.4.4:11010"
	f.call(enable, 204)
	read(t, direct, "")
	direct = client(t, root, nextListener(t, started).Addr().String(), &first)
	getProbe(t, local, "network", &other)
	if other.Secret == g.Secret || other.Epoch == g.Epoch || other.Name == g.Name || other.Bootstrap != enable.Bootstrap {
		t.Fatal("更换引导时没有更换组网凭据")
	}
	checkPath(t, direct, "direct", other.Epoch)
	f.call(command{Action: "disable_public"}, 204)
	read(t, direct, "")
	checkPath(t, local, "lan", "")
	getProbe(t, local, "network", &off)
	if off != (mesh.Grant{}) || f.snapshot().Public.Enabled {
		t.Fatal("关闭公网后仍然分发配置")
	}
	f.restart()
	if f.snapshot().Public.Enabled || len(started) != 0 {
		t.Fatal("关闭后重启仍然组网")
	}
	read(t, client(t, root, f.host.api.Addr().String(), &first), a.id)
}

func TestPublicIdentityAndRevocation(t *testing.T) {
	f, started := publicFixture(t)
	business := f.business
	f.business = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
			t.Error("业务未保留连接的实际来源地址")
		}
		business.ServeHTTP(w, r)
	})
	f.enable()
	a, b := phone(t), phone(t)
	first, second := f.approve(a), f.approveAs(b, "approve_workspace")
	f.call(publicCommand(), 204)
	invite := f.scan()
	addr := nextListener(t, started).Addr().String()
	local := client(t, invite.Root, invite.Address, &first)
	direct := client(t, invite.Root, addr, &first)
	pair := client(t, invite.Root, invite.Pair, nil)
	for _, tc := range []struct {
		c                    *http.Client
		method, path, header string
	}{
		{direct, "GET", "/_ct0x/network", ""},
		{direct, "GET", "/_ct0x/network", "X-CT0X-Path"},
		{pair, "GET", "/_ct0x/network", ""},
		{pair, "GET", "/_ct0x/path", ""},
		{local, "GET", "/_ct0x/network?", ""},
		{local, "GET", "/_ct0x/network?x=1", ""},
		{local, "GET", "/_ct0x/%6eetwork", ""},
		{local, "GET", "/_ct0x/other", ""},
		{local, "POST", "/_ct0x/network", ""},
		{local, "GET", "/_ct0x/network", "Origin"},
		{local, "GET", "/_ct0x/network", "Sec-Fetch-Site"},
		{local, "GET", "/_ct0x/network", "X-Forwarded-For"},
	} {
		req, err := http.NewRequest(tc.method, "https://"+serverName+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.header != "" {
			req.Header.Set(tc.header, "lan")
		}
		res, err := tc.c.Do(req)
		if err != nil {
			t.Fatal("设备入口未返回拒绝结果")
		}
		res.Body.Close()
		if res.StatusCode != 403 || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("未拒绝 %s %s %s", tc.method, tc.path, tc.header)
		}
	}
	read(t, client(t, invite.Root, addr, nil), "")
	if f.reads.Load() != 0 {
		t.Fatal("设备内部请求或无证书请求进入业务处理器")
	}
	req, err := http.NewRequest("GET", "https://"+serverName+"/data", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-CT0X-Device-ID", b.id)
	req.Header.Set("X-CT0X-Workspace", "true")
	res, err := direct.Do(req)
	if err != nil {
		t.Fatal("直连设备读取失败")
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(body) != a.id {
		t.Fatal("请求头改变了已认证设备的身份或权限")
	}
	writer := client(t, invite.Root, addr, &second)
	read(t, writer, b.id+":workspace")
	var streams []*http.Response
	for _, c := range []*http.Client{local, direct} {
		read(t, c, a.id)
		res, err := c.Get("https://" + serverName + "/stream")
		if err != nil {
			t.Fatal("未建立业务流")
		}
		defer res.Body.Close()
		buf := make([]byte, len(a.id))
		if _, err := io.ReadFull(res.Body, buf); err != nil || string(buf) != a.id {
			t.Fatal("业务流身份错误")
		}
		streams = append(streams, res)
	}
	f.call(command{Action: "remove", ID: a.id}, 204)
	for _, res := range streams {
		select {
		case id := <-f.canceled:
			if id != a.id {
				t.Fatal("取消了其他设备的业务")
			}
		case <-time.After(time.Second):
			t.Fatal("吊销未中断所有入口")
		}
		if n, err := res.Body.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Fatal("吊销后仍在发送业务数据")
		}
	}
	read(t, local, "")
	read(t, direct, "")
	read(t, client(t, invite.Root, addr, &first), "")
	read(t, writer, b.id+":workspace")
	f.restart()
	addr = nextListener(t, started).Addr().String()
	read(t, client(t, invite.Root, addr, &first), "")
	read(t, client(t, invite.Root, addr, &second), b.id+":workspace")
}

func (f *fixture) waitStatus(match func(status) bool) {
	f.t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		if match(f.snapshot()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	f.t.Fatal("远程访问状态未按预期变化")
}

func (f *fixture) refresh() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.monitor.Reset(0)
}

func TestPublicWhileLANUnavailable(t *testing.T) {
	f, started := publicFixture(t)
	var offline atomic.Bool
	interfaces := f.network.interfaces
	f.network.interfaces = func() ([]lan.Interface, error) {
		if offline.Load() {
			return nil, nil
		}
		return interfaces()
	}
	f.Manager.network.interfaces = f.network.interfaces
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	root := f.state.Root
	local := client(t, root, f.host.api.Addr().String(), &cert)
	f.call(publicCommand(), 204)
	direct := client(t, root, nextListener(t, started).Addr().String(), &cert)
	var g mesh.Grant
	getProbe(t, local, "network", &g)
	offline.Store(true)
	f.refresh()
	f.waitStatus(func(s status) bool { return s.Enabled && s.Error != "" && s.Public.Enabled })
	read(t, local, "")
	read(t, direct, h.id)
	f.call(command{Action: "invite"}, 409)
	f.restart()
	direct = client(t, root, nextListener(t, started).Addr().String(), &cert)
	checkPath(t, direct, "direct", g.Epoch)
	offline.Store(false)
	f.refresh()
	f.waitStatus(func(s status) bool { return s.Enabled && s.Error == "" && s.Public.Enabled })
	checkPath(t, client(t, root, f.host.api.Addr().String(), &cert), "lan", g.Epoch)
	read(t, direct, h.id)
	offline.Store(true)
	f.refresh()
	f.waitStatus(func(s status) bool { return s.Error != "" })
	f.call(command{Action: "disable"}, 204)
	read(t, direct, "")
	offline.Store(false)
	f.restart()
	s := f.snapshot()
	if s.Enabled || s.Public.Enabled || len(started) != 0 || f.active.Load() != 0 {
		t.Fatal("总关闭后仍在监听")
	}
}

func TestPublicRecoversWithoutChangingGrant(t *testing.T) {
	f, started := publicFixture(t)
	listen := f.network.direct
	var failed atomic.Bool
	f.Manager.network.direct = func(ctx context.Context, g mesh.Grant) (net.Listener, error) {
		if !failed.Swap(true) {
			return nil, errors.New("internal node failure")
		}
		return listen(ctx, g)
	}
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	root := f.state.Root
	local := client(t, root, f.host.api.Addr().String(), &cert)
	f.call(publicCommand(), 204)
	f.waitStatus(func(s status) bool { return s.Public.Enabled && s.Public.Error != "" })
	if strings.Contains(f.snapshot().Public.Error, "internal") {
		t.Fatal("泄漏了底层组网错误")
	}
	var g mesh.Grant
	getProbe(t, local, "network", &g)
	f.refresh()
	ln := nextListener(t, started)
	checkPath(t, client(t, root, ln.Addr().String(), &cert), "direct", g.Epoch)
	ln.Close()
	f.waitStatus(func(s status) bool { return s.Public.Error != "" })
	f.refresh()
	ln = nextListener(t, started)
	checkPath(t, client(t, root, ln.Addr().String(), &cert), "direct", g.Epoch)
	checkPath(t, local, "lan", g.Epoch)
	if f.snapshot().Public.Error != "" {
		t.Fatal("恢复监听后错误未清除")
	}
}

func TestPublicDisableDuringStartup(t *testing.T) {
	f := setup(t)
	started := make(chan string, 1)
	f.Manager.network.direct = func(ctx context.Context, _ mesh.Grant) (net.Listener, error) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		started <- ln.Addr().String()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("启动未被取消")
		}
		return ln, nil
	}
	f.enable()
	f.call(publicCommand(), 204)
	select {
	case addr := <-started:
		f.call(command{Action: "disable_public"}, 204)
		if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			conn.Close()
			t.Fatal("关闭返回后仍然可以接入迟到的监听器")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("组网未开始")
	}
	if s := f.snapshot(); s.Public.Enabled || !s.Enabled {
		t.Fatal("关闭公网影响了局域网开关")
	}
}

func TestPublicMissingSecret(t *testing.T) {
	f, started := publicFixture(t)
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	root := f.state.Root
	f.call(publicCommand(), 204)
	nextListener(t, started)
	var g mesh.Grant
	getProbe(t, client(t, root, f.host.api.Addr().String(), &cert), "network", &g)
	f.Close()
	if keyring.Delete(publicService, digest(root)+"."+g.Epoch) != nil {
		t.Fatal("未能模拟组网凭据丢失")
	}
	f.restart()
	if s := f.snapshot(); s.Public.Enabled || !s.Public.RestartPending || s.Public.Error == "" || !s.Enabled || len(started) != 0 {
		t.Fatal("组网凭据缺失后仍自动组网或影响了局域网")
	}
	local := client(t, root, f.host.api.Addr().String(), &cert)
	checkPath(t, local, "lan", "")
	f.call(publicCommand(), 204)
	nextListener(t, started)
	var updated mesh.Grant
	getProbe(t, local, "network", &updated)
	if mesh.Validate(updated) != nil || updated.Epoch == g.Epoch || updated.Secret == g.Secret {
		t.Fatal("主动恢复未更换组网凭据")
	}
}

func (f *fixture) lockKeyring() func() {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	id := digest(f.state.Root)
	networkID := id + "." + f.state.Public
	hostKey, err := keyring.Get(keyService, id)
	if err != nil {
		f.t.Fatal("模拟安全存储中缺少主机身份")
	}
	grant, err := keyring.Get(publicService, networkID)
	if err != nil {
		f.t.Fatal("模拟安全存储中缺少组网配置")
	}
	keyring.MockInitWithError(errors.New("安全存储暂时不可用"))
	return func() {
		f.t.Helper()
		f.mu.Lock()
		defer f.mu.Unlock()
		keyring.MockInit()
		if keyring.Set(keyService, id, hostKey) != nil || keyring.Set(publicService, networkID, grant) != nil {
			f.t.Fatal("模拟安全存储恢复失败")
		}
	}
}

func TestPublicCancelWhileKeyringLocked(t *testing.T) {
	f, started := publicFixture(t)
	f.enable()
	h := phone(t)
	cert := f.approve(h)
	root := f.state.Root
	f.call(publicCommand(), 204)
	nextListener(t, started)
	f.Close()
	unlock := f.lockKeyring()
	f.restart()
	f.call(command{Action: "enable", Interface: "test"}, 409)
	if s := f.snapshot(); s.Enabled || s.Public.Enabled || !s.Public.RestartPending || s.Error == "" || len(started) != 0 {
		t.Fatal("主机身份不可用时未保留可取消的公网自动启动状态")
	}
	f.call(command{Action: "disable_public"}, 409)
	if s := f.snapshot(); s.Public.RestartPending || s.Public.Enabled || s.Public.Error == "" {
		t.Fatal("未区分取消自动启动和清除旧密钥的结果")
	}
	unlock()
	f.restart()
	if s := f.snapshot(); !s.Enabled || s.Public.Enabled || s.Public.RestartPending || len(started) != 0 {
		t.Fatal("已取消自动启动，安全存储恢复后仍组网或未恢复局域网")
	}
	read(t, client(t, root, f.host.api.Addr().String(), &cert), h.id)
}

func TestPublicRetryFailedDisable(t *testing.T) {
	for _, action := range []string{"disable_public", "disable"} {
		t.Run(action, func(t *testing.T) {
			f, started := publicFixture(t)
			f.enable()
			h := phone(t)
			cert := f.approve(h)
			root := f.state.Root
			f.call(publicCommand(), 204)
			direct := client(t, root, nextListener(t, started).Addr().String(), &cert)
			read(t, direct, h.id)
			unlock := f.lockKeyring()
			f.mu.Lock()
			file := f.file
			f.file = filepath.Join(file, "devices.json")
			f.mu.Unlock()
			f.call(command{Action: action}, 409)
			read(t, direct, "")
			if s := f.snapshot(); s.Enabled != (action == "disable_public") || s.Public.Enabled || !s.Public.RestartPending || s.Public.Error == "" {
				t.Fatal("关闭未保存时未显示待取消的公网设置")
			}
			f.mu.Lock()
			f.file = file
			f.mu.Unlock()
			unlock()
			f.enable()
			if s := f.snapshot(); s.Public.Enabled || !s.Public.RestartPending || len(started) != 0 {
				t.Fatal("仅开启局域网时自动恢复了关闭未保存的公网设置")
			}
			local := client(t, root, f.host.api.Addr().String(), &cert)
			checkPath(t, local, "lan", "")
			f.call(command{Action: "disable_public"}, 204)
			if s := f.snapshot(); !s.Enabled || s.Public.Enabled || s.Public.RestartPending || s.Public.Error != "" {
				t.Fatal("重试关闭公网后仍有自动启动记录或影响了局域网")
			}
			read(t, local, h.id)
			f.restart()
			if s := f.snapshot(); !s.Enabled || s.Public.Enabled || s.Public.RestartPending || len(started) != 0 {
				t.Fatal("重试取消后重启仍然组网")
			}
			read(t, client(t, root, f.host.api.Addr().String(), &cert), h.id)
		})
	}
}
