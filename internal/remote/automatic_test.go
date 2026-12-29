package remote

import (
	"net/netip"
	"testing"

	"agentworkspace/internal/remote/lan"
	"agentworkspace/internal/remote/mesh"
)

func TestAutomaticRequiresConsentAndCurrentLANGrant(t *testing.T) {
	f, started := publicFixture(t)
	auto := command{Action: "enable_auto", Interface: "test", Acknowledge: true}
	f.call(auto, 409)
	f.enable()
	f.call(auto, 409)
	f.call(command{Action: "enable_auto", Acknowledge: true, Bootstrap: "tcp://8.8.8.8:11010"}, 400)
	v6 := netip.MustParseAddr("2606:4700:4700::1111")
	v4 := netip.MustParseAddr("8.8.8.8")
	f.network.addresses = func(link lan.Interface) []netip.Addr {
		if link.Name != "test" {
			t.Error("未使用选定的局域网接口")
		}
		return []netip.Addr{netip.MustParseAddr("192.168.0.1"), v4, v6}
	}
	f.mu.Lock()
	f.Manager.network.addresses = f.network.addresses
	f.mu.Unlock()
	f.call(command{Action: "enable_auto", Interface: "test"}, 409)
	f.call(command{Action: "enable_auto", Acknowledge: true}, 409)
	f.call(command{Action: "enable_auto", Interface: "old", Acknowledge: true}, 409)
	if len(started) != 0 || f.snapshot().Public.Enabled {
		t.Fatal("未确认就启动公网监听")
	}
	a, b := phone(t), phone(t)
	first, second := f.approveAs(a, "approve_workspace"), f.approve(b)
	root := f.state.Root
	local := client(t, root, f.host.api.Addr().String(), &first)
	f.call(auto, 204)
	addr := nextListener(t, started).Addr().String()
	f.waitStatus(func(s status) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return s.Public.Enabled && s.Public.Error == "" && f.public != nil && f.public.api != nil
	})
	s := f.snapshot().Public
	if s.Direct != netip.AddrPortFrom(v6, f.state.Port).String() || s.Bootstrap != "" || s.STUN != "" || s.Relay || s.Epoch == "" {
		t.Fatal("未使用网卡的独立公网地址")
	}
	f.call(auto, 204)
	f.call(publicCommand(), 409)
	f.call(relayCommand(s.Epoch), 409)
	if len(started) != 0 || f.snapshot().Public.Epoch != s.Epoch {
		t.Fatal("重复启用或混合授权更改了监听")
	}
	read(t, client(t, root, addr, &first), "")
	var g mesh.Grant
	getProbe(t, local, "network", &g)
	if mesh.Validate(g) != nil || g.Epoch != s.Epoch || g.Direct != s.Direct {
		t.Fatal("局域网未同步有效自动直连地址")
	}
	direct := client(t, root, addr, &first)
	checkPath(t, direct, "direct", g.Epoch)
	read(t, direct, a.id+":workspace")
	read(t, client(t, root, addr, &second), "")
	read(t, client(t, root, addr, nil), "")
	f.restart()
	read(t, direct, "")
	addr = nextListener(t, started).Addr().String()
	direct = client(t, root, addr, &first)
	checkPath(t, direct, "direct", g.Epoch)
	f.mu.Lock()
	f.Manager.network.addresses = func(lan.Interface) []netip.Addr { return []netip.Addr{netip.MustParseAddr("fd00::1")} }
	f.refreshPublic()
	f.mu.Unlock()
	read(t, direct, "")
	if f.snapshot().Public.Error == "" || len(started) != 0 {
		t.Fatal("公网地址失效后未暂停监听")
	}
	f.mu.Lock()
	f.Manager.network.addresses = func(lan.Interface) []netip.Addr { return []netip.Addr{v4} }
	f.refreshPublic()
	f.mu.Unlock()
	addr = nextListener(t, started).Addr().String()
	direct = client(t, root, addr, &first)
	read(t, direct, "")
	local = client(t, root, f.host.api.Addr().String(), &first)
	var next mesh.Grant
	getProbe(t, local, "network", &next)
	if next.Epoch == g.Epoch || next.Direct != netip.AddrPortFrom(v4, f.state.Port).String() {
		t.Fatal("地址变更未要求重新同步")
	}
	read(t, direct, a.id+":workspace")
	f.call(command{Action: "remove", ID: a.id}, 204)
	read(t, direct, "")
	f.call(command{Action: "disable_public"}, 204)
	if f.snapshot().Public.Enabled || !f.snapshot().Enabled {
		t.Fatal("关闭公网影响了局域网")
	}
	f.restart()
	if len(started) != 0 || f.snapshot().Public.Enabled {
		t.Fatal("重启后意外恢复已关闭的公网")
	}
}
