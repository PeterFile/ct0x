package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/remote/mesh"
)

func automaticGrant() mesh.Grant {
	g := deviceGrant()
	g.Bootstrap = ""
	g.Direct = "[2606:4700:4700::1111]:58117"
	return g
}

func TestAutomaticDirectUsesOnlyApprovedAddressAndReturnsToLAN(t *testing.T) {
	root := makeRoot(t)
	keys := testKeys{}
	g := automaticGrant()
	var local atomic.Bool
	local.Store(true)
	var dials, writes atomic.Int32
	lan := root.server(false, func(w http.ResponseWriter, r *http.Request) {
		checkProbe(t, r)
		switch r.URL.Path {
		case "/_ct0x/path":
			pathReply(w, "lan", g.Epoch)
		case "/_ct0x/network":
			json.NewEncoder(w).Encode(g)
		case "/api/v1/conversations":
			io.WriteString(w, "lan")
		default:
			t.Error("局域网收到了重发操作或意外请求")
		}
	})
	started, verified, closed := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	peer := root.server(false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ct0x/path":
			checkProbe(t, r)
			started <- struct{}{}
			select {
			case <-verified:
				pathReply(w, "direct", g.Epoch)
			case <-r.Context().Done():
			}
		case "/api/v1/events":
			holdStream(t, w, r, closed)
		case "/api/v1/projects":
			if r.Method != http.MethodPost || len(r.TLS.VerifiedChains) == 0 || writes.Add(1) != 1 {
				t.Error("直连操作未验证身份或重复执行")
			}
			local.Store(true)
			panic(http.ErrAbortHandler)
		default:
			t.Error("公网直连收到了配置查询或意外请求")
		}
	})
	h := pairedHost(t, root, lan.Listener.Addr().String(), keys, mesh.Grant{})
	_, _, v := pathClient(t, keys, network{
		valid: func(a string) bool { return local.Load() && loopback(a) },
		dialDirect: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			if network != "tcp" || address != g.Direct || local.Load() {
				t.Error("未使用局域网优先或拨号地址偏离授权")
				return nil, unreachable
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", peer.Listener.Addr().String())
		},
	}, h)
	if string(call(t, v, "api/v1/conversations", nil, 200)) != "lan" || dials.Load() != 0 {
		t.Fatal("配对后未优先使用局域网")
	}
	visible(t, v, false)
	local.Store(false)
	visible(t, v, true)
	receive(t, started)
	if current(t, v).Path == "direct" {
		t.Fatal("完成双向认证和主机探活前显示了直连")
	}
	call(t, v, "api/v1/projects", []byte("{}"), 502)
	close(verified)
	stream(t, v)
	if current(t, v).Path != "direct" || bytes.Contains(call(t, v, controlPath+"status", nil, 200), []byte(g.Direct)) {
		t.Fatal("直连路径未确认或向网页泄露了公网地址")
	}
	call(t, v, "api/v1/projects", []byte("{}"), 502)
	receive(t, closed)
	if string(call(t, v, "api/v1/conversations", nil, 200)) != "lan" || current(t, v).Path != "lan" || writes.Load() != 1 {
		t.Fatal("未切回局域网或写入次数错误")
	}
}

func TestAutomaticDirectRejectsUnverifiedHostOrGrant(t *testing.T) {
	for _, mode := range []string{"wrong root", "wrong path", "stale epoch", "relay", "mixed", "loopback", "hostname"} {
		t.Run(mode, func(t *testing.T) {
			root := makeRoot(t)
			issuer := root
			g := automaticGrant()
			g.Direct = "1.1.1.1:58117"
			invalid := false
			switch mode {
			case "wrong root":
				issuer = makeRoot(t)
			case "mixed":
				g.Bootstrap, invalid = deviceGrant().Bootstrap, true
			case "loopback":
				g.Direct, invalid = "127.0.0.1:58117", true
			case "hostname":
				g.Direct, invalid = "localhost:58117", true
			}
			peer := issuer.server(false, func(w http.ResponseWriter, r *http.Request) {
				checkProbe(t, r)
				if r.URL.Path != "/_ct0x/path" {
					t.Error("授权不符时发送了业务请求")
					return
				}
				switch mode {
				case "wrong path":
					pathReply(w, "lan", g.Epoch)
				case "stale epoch":
					pathReply(w, "direct", rand.Text())
				case "relay":
					relayReply(w, "direct", g.Epoch)
				default:
					t.Error("地址或主机身份不符时仍发出了探活请求")
				}
			})
			var dials atomic.Int32
			keys := testKeys{}
			h := pairedHost(t, root, "", keys, g)
			_, _, v := pathClient(t, keys, network{dialDirect: func(ctx context.Context, network, address string) (net.Conn, error) {
				dials.Add(1)
				if invalid || network != "tcp" || address != g.Direct {
					t.Error("拨号目标未通过直连校验")
					return nil, unreachable
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp", peer.Listener.Addr().String())
			}}, h)
			call(t, v, "api/v1/conversations", nil, 502)
			if current(t, v).Path != "unreachable" || (dials.Load() == 0) != invalid {
				t.Fatal("直连配置、证书或路径校验未生效")
			}
		})
	}
}
