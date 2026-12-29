package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/remote/mesh"
	"github.com/zalando/go-keyring"
)

func relayCommand(epoch string) command {
	return command{Action: "allow_relay", Relay: "tcp://8.8.4.4:11010", Epoch: epoch, Acknowledge: true}
}

func TestRelayRequiresSeparateConsent(t *testing.T) {
	f, started := publicFixture(t)
	f.enable()
	f.call(relayCommand(""), 409)
	direct := publicCommand()
	mixed := direct
	mixed.Relay = direct.Bootstrap
	f.call(mixed, 409)
	if f.snapshot().Public.Enabled || len(started) != 0 {
		t.Fatal("未开启公网直连就接受了中继配置")
	}
	f.call(direct, 204)
	nextListener(t, started)
	before := f.snapshot().Public
	if !before.Enabled || before.Relay || before.Epoch == "" {
		t.Fatal("公网直连缺少独立的设置版本或自动开启了中继")
	}
	allow := relayCommand(before.Epoch)
	for _, change := range []func(*command){
		func(c *command) { c.Acknowledge = false },
		func(c *command) { c.Epoch = "" },
		func(c *command) { c.Relay = "" },
		func(c *command) { c.Relay = "tcp://192.168.0.1:11010" },
		func(c *command) { c.Relay += "/?peer=other" },
		func(c *command) { c.Bootstrap = direct.Bootstrap },
		func(c *command) { c.STUN = direct.STUN },
		func(c *command) { c.Interface = "test" },
	} {
		invalid := allow
		change(&invalid)
		f.call(invalid, 409)
	}
	f.call(command{Action: "disable_relay", Epoch: before.Epoch}, 409)
	for _, extra := range []string{`"stun":""`, `"bootstrap":null`, `"acknowledge":false`, `"Relay":""`} {
		body, _ := json.Marshal(allow)
		raw := "{" + extra + "," + string(body[1:])
		w := httptest.NewRecorder()
		f.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/remote", strings.NewReader(raw)))
		if w.Code != 400 && w.Code != 409 {
			t.Fatal("中继授权接受了混填或重复字段")
		}
	}
	if f.snapshot().Public != before || len(started) != 0 {
		t.Fatal("无效授权改变了原公网设置")
	}
	direct.STUN = ""
	f.call(direct, 204)
	nextListener(t, started)
	f.call(allow, 409)
	allow.Epoch = f.snapshot().Public.Epoch
	allow.Relay = direct.Bootstrap
	f.call(allow, 204)
	nextListener(t, started)
	after := f.snapshot().Public
	if !after.Relay || after.Epoch == allow.Epoch || after.Bootstrap != allow.Relay {
		t.Fatal("明确允许同一地址转发后未轮换授权")
	}
	f.call(command{Action: "disable_relay", Epoch: allow.Epoch}, 409)
	f.call(command{Action: "disable_relay", Epoch: after.Epoch, Relay: allow.Relay}, 409)
	f.call(relayCommand(after.Epoch), 409)
	f.call(direct, 409)
	if f.snapshot().Public != after || len(started) != 0 {
		t.Fatal("未撤销中继就更换了节点")
	}
}

func checkRelayPath(t *testing.T, cl *http.Client, path, epoch string) {
	t.Helper()
	var data map[string]any
	getProbe(t, cl, "path", &data)
	if len(data) != 3 || data["path"] != path || data["epoch"] != epoch || data["relay"] != true {
		t.Fatal("探活未分别返回入口、代次和中继授权")
	}
}

func checkRelayStream(t *testing.T, f *fixture, cl *http.Client, id string) func() {
	t.Helper()
	res, err := cl.Get("https://" + serverName + "/stream")
	if err != nil {
		t.Fatal("设备未建立业务流")
	}
	t.Cleanup(func() { res.Body.Close() })
	b := make([]byte, len(id))
	if _, err := io.ReadFull(res.Body, b); err != nil || string(b) != id {
		t.Fatal("业务流身份错误")
	}
	return func() {
		t.Helper()
		select {
		case got := <-f.canceled:
			if got != id {
				t.Fatal("中断了错误设备的业务流")
			}
		case <-time.After(time.Second):
			t.Fatal("旧公网业务流仍未中断")
		}
		if n, err := res.Body.Read(b); n != 0 || err == nil {
			t.Fatal("旧公网连接仍可接收数据")
		}
		read(t, cl, "")
	}
}

func TestRelayRotationAndLANSync(t *testing.T) {
	f, started := publicFixture(t)
	controls := &terminalRecorder{}
	f.terminals = controls
	f.enable()
	a, b := phone(t), phone(t)
	first, second := f.approve(a), f.approveAs(b, "approve_workspace")
	root, addr := f.state.Root, f.host.api.Addr().String()
	local := client(t, root, addr, &first)
	writer := client(t, root, addr, &second)
	f.call(publicCommand(), 204)
	old := client(t, root, nextListener(t, started).Addr().String(), &first)
	var original, other mesh.Grant
	getProbe(t, local, "network", &original)
	getProbe(t, writer, "network", &other)
	closed := checkRelayStream(t, f, old, a.id)
	allow := relayCommand(original.Epoch)
	f.call(allow, 204)
	closed()
	next := nextListener(t, started).Addr().String()
	s := f.snapshot()
	p := s.Public
	if !s.Enabled || s.TerminalControl || !p.Enabled || !p.Relay || p.Bootstrap != allow.Relay || p.STUN != "" || p.Epoch == original.Epoch {
		t.Fatal("自管中继未替换原引导配置或改变了其他授权")
	}
	checkRelayPath(t, local, "lan", p.Epoch)
	read(t, client(t, root, next, &first), "")
	for _, header := range []string{"Origin", "Sec-Fetch-Site", "X-Forwarded-For"} {
		req, _ := http.NewRequest("GET", "https://"+serverName+"/_ct0x/network", nil)
		req.Header.Set(header, "lan")
		res, err := local.Do(req)
		if err != nil {
			t.Fatal("局域网入口未响应")
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatal("网页或转发请求取得了组网配置")
		}
	}
	read(t, client(t, root, next, &first), "")
	var g mesh.Grant
	getProbe(t, local, "network", &g)
	if mesh.Validate(g) != nil || !g.Relay || g.Epoch != p.Epoch || g.Bootstrap != p.Bootstrap || g.STUN != "" ||
		g.Secret == original.Secret || g.Name == original.Name || g.Address != original.Address {
		t.Fatal("局域网未分发仅含自管节点的新凭据，或更改了设备地址")
	}
	if _, err := keyring.Get(publicService, digest(root)+"."+original.Epoch); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("安全存储仍保留旧公网凭据")
	}
	disk, err := os.ReadFile(f.file)
	if err != nil {
		t.Fatal(err)
	}
	for _, buf := range [][]byte{disk, f.call(command{}, 200)} {
		if bytes.Contains(buf, []byte(g.Secret)) || bytes.Contains(buf, []byte(g.Name)) {
			t.Fatal("明文登记或设置响应包含中继组网凭据")
		}
	}
	remote := client(t, root, next, &first)
	checkRelayPath(t, remote, "direct", g.Epoch)
	res, err := remote.Get("https://" + serverName + "/_ct0x/network")
	if err != nil {
		t.Fatal("公网入口未响应")
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("公网入口分发了组网凭据")
	}
	read(t, client(t, root, next, &second), "")
	getProbe(t, writer, "network", &other)
	if other.Address == g.Address {
		t.Fatal("两台设备分配了相同地址")
	}
	other.Address = g.Address
	if other != g {
		t.Fatal("两台设备取得了不同的中继设置")
	}
	active := client(t, root, next, &second)
	read(t, active, b.id+":workspace")
	f.call(command{Action: "allow_terminal"}, 204)
	closed = checkRelayStream(t, f, remote, a.id)
	f.call(command{Action: "remove", ID: a.id}, 204)
	closed()
	read(t, local, "")
	read(t, client(t, root, next, &first), "")
	if controls.revoked != a.id {
		t.Fatal("移除设备未收回终端控制")
	}
	closed = checkRelayStream(t, f, active, b.id+":workspace")
	f.call(command{Action: "disable_relay", Epoch: g.Epoch}, 204)
	closed()
	if s := f.snapshot(); !s.Enabled || !s.TerminalControl || s.Public != (publicStatus{}) {
		t.Fatal("撤销中继未关闭公网或改变了局域网和终端授权")
	}
	var off mesh.Grant
	getProbe(t, writer, "network", &off)
	if off != (mesh.Grant{}) {
		t.Fatal("撤销后仍分发组网凭据")
	}
	read(t, writer, b.id+":workspace")
	f.restart()
	if f.snapshot().Public.Enabled || len(started) != 0 {
		t.Fatal("撤销后重启恢复了旧节点")
	}
}

func TestRelayRestartAndDisable(t *testing.T) {
	for _, action := range []string{"disable_public", "disable"} {
		t.Run(action, func(t *testing.T) {
			f, started := publicFixture(t)
			f.enable()
			a := phone(t)
			cert := f.approve(a)
			root := f.state.Root
			f.call(publicCommand(), 204)
			nextListener(t, started)
			f.call(relayCommand(f.snapshot().Public.Epoch), 204)
			nextListener(t, started)
			var g mesh.Grant
			getProbe(t, client(t, root, f.host.api.Addr().String(), &cert), "network", &g)
			f.restart()
			active := client(t, root, nextListener(t, started).Addr().String(), &cert)
			checkRelayPath(t, active, "direct", g.Epoch)
			f.call(command{Action: action}, 204)
			read(t, active, "")
			f.restart()
			if s := f.snapshot(); s.Enabled != (action == "disable_public") || s.Public != (publicStatus{}) || len(started) != 0 {
				t.Fatal("关闭后重启仍允许中继或错误改变局域网开关")
			}
		})
	}
}

func TestRelayPausedWhileKeyringLocked(t *testing.T) {
	f, started := publicFixture(t)
	f.enable()
	f.call(publicCommand(), 204)
	nextListener(t, started)
	f.call(relayCommand(f.snapshot().Public.Epoch), 204)
	nextListener(t, started)
	f.Close()
	unlock := f.lockKeyring()
	f.restart()
	s := f.snapshot().Public
	if !s.RestartPending || !s.Relay || s.Enabled || s.Bootstrap != "" || s.Epoch != "" || len(started) != 0 {
		t.Fatal("安全存储不可用时未明确保留暂停的中继授权")
	}
	f.call(command{Action: "disable_public"}, 409)
	unlock()
	f.restart()
	if s := f.snapshot(); !s.Enabled || s.Public != (publicStatus{}) || len(started) != 0 {
		t.Fatal("取消后重启仍尝试恢复中继或没有恢复局域网")
	}
}

func TestRelayRestoreRequiresHostApproval(t *testing.T) {
	for _, change := range []string{"enable", "downgrade", "replace"} {
		t.Run(change, func(t *testing.T) {
			f, started := publicFixture(t)
			f.enable()
			direct := publicCommand()
			direct.STUN = ""
			f.call(direct, 204)
			nextListener(t, started)
			if change != "enable" {
				f.call(relayCommand(f.snapshot().Public.Epoch), 204)
				nextListener(t, started)
			}
			key := digest(f.state.Root) + "." + f.snapshot().Public.Epoch
			f.Close()
			raw, err := keyring.Get(publicService, key)
			var g mesh.Grant
			if err != nil || json.Unmarshal([]byte(raw), &g) != nil {
				t.Fatal("未找到已保存的公网设置")
			}
			if change == "replace" {
				g.Bootstrap = direct.Bootstrap
			} else {
				g.Relay = !g.Relay
			}
			data, err := json.Marshal(g)
			if err != nil || mesh.Validate(g) != nil || keyring.Set(publicService, key, string(data)) != nil {
				t.Fatal("未能模拟与主机授权不一致的有效配置")
			}
			f.restart()
			s := f.snapshot()
			if !s.Enabled || s.Public.Enabled || s.Public.Error == "" || !s.Public.RestartPending || len(started) != 0 {
				t.Fatal("未经主机重新确认就启用了不同的公网配置")
			}
			if s.Public.Relay != (change != "enable") {
				t.Fatal("暂停状态未反映主机原有的中继授权")
			}
			f.call(command{Action: "disable_public"}, 204)
			if f.snapshot().Public != (publicStatus{}) {
				t.Fatal("无法清除不一致的公网配置")
			}
		})
	}
}

func TestRelayFailureDoesNotRestoreBootstrap(t *testing.T) {
	f, started := publicFixture(t)
	f.enable()
	f.call(publicCommand(), 204)
	nextListener(t, started)
	before := f.snapshot().Public
	unlock := f.lockKeyring()
	f.call(relayCommand(before.Epoch), 409)
	unlock()
	f.restart()
	if s := f.snapshot(); !s.Enabled || s.Public.Enabled || s.Public.RestartPending || len(started) != 0 {
		t.Fatal("安全存储失败后自动使用了旧公网配置")
	}
	f.call(publicCommand(), 204)
	nextListener(t, started)
	allow := relayCommand(f.snapshot().Public.Epoch)
	listen := f.network.direct
	var failed atomic.Bool
	f.mu.Lock()
	f.Manager.network.direct = func(ctx context.Context, g mesh.Grant) (net.Listener, error) {
		if !g.Relay || g.Bootstrap != allow.Relay || g.STUN != "" {
			t.Error("启动失败后尝试回落到其他节点")
		}
		if !failed.Swap(true) {
			return nil, errors.New("node failure")
		}
		return listen(ctx, g)
	}
	f.mu.Unlock()
	f.call(allow, 204)
	f.waitStatus(func(s status) bool { return s.Public.Relay && s.Public.Error != "" })
	p := f.snapshot().Public
	f.refresh()
	nextListener(t, started)
	f.waitStatus(func(s status) bool { return s.Public.Error == "" })
	if after := f.snapshot().Public; !after.Enabled || !after.Relay || after.Epoch != p.Epoch || after.Bootstrap != allow.Relay {
		t.Fatal("恢复时改变了自管中继授权")
	}
}
