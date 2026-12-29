package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"agentworkspace/client/shell"
	"agentworkspace/internal/remote/mesh"
)

type loopPeer struct {
	address string
	online  atomic.Bool
	dials   atomic.Int32
	closed  chan struct{}
}

func newLoopPeer(address string) *loopPeer {
	p := &loopPeer{address: address, closed: make(chan struct{})}
	p.online.Store(true)
	return p
}

func (p *loopPeer) Direct(ctx context.Context) bool {
	return ctx.Err() == nil && p.online.Load()
}

func (p *loopPeer) Dial(ctx context.Context) (net.Conn, error) {
	p.dials.Add(1)
	return (&net.Dialer{}).DialContext(ctx, "tcp4", p.address)
}

func (p *loopPeer) Close() error {
	p.online.Store(false)
	close(p.closed)
	return nil
}

func deviceGrant() mesh.Grant {
	return mesh.Grant{Epoch: rand.Text(), Name: rand.Text(), Secret: rand.Text(), Address: "10.134.56.2", Bootstrap: "tcp://8.8.8.8:11010"}
}

func pairedHost(t *testing.T, root testRoot, address string, keys testKeys, g mesh.Grant) host {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	cert := root.issue(pub, x509.ExtKeyUsageClientAuth)
	h := host{Root: root.root.Raw, Device: fingerprint(cert.RawSubjectPublicKeyInfo), Certificate: cert.Raw, Address: address, Public: g != (mesh.Grant{})}
	keys[h.key()] = key.Seed()
	if h.Public {
		keys[h.networkKey()] = encode(t, g)
	}
	return h
}

func pathClient(t *testing.T, keys testKeys, links network, hosts ...host) (*client, *testWindows, *shell.View) {
	t.Helper()
	windows := &testWindows{next: make(chan *shell.View, 1)}
	if links.valid == nil {
		links.valid = loopback
	}
	if links.open == nil {
		links.open = func(context.Context, mesh.Grant) (meshNode, error) {
			t.Error("未经授权启动了公网连接")
			return nil, unreachable
		}
	}
	c := &client{dir: t.TempDir(), keys: keys, links: links, assets: fstest.MapFS{"index.html": {Data: []byte("<head></head>")}}, show: windows.show}
	c.book = registry{Hosts: map[string]host{}}
	for _, h := range hosts {
		id := fingerprint(h.Root)
		if c.book.Active == "" {
			c.book.Active = id
		}
		c.book.Hosts[id] = h
	}
	if c.save() != nil || c.restore() != nil {
		t.Fatal("无法恢复主机记录")
	}
	t.Cleanup(func() { windows.close() })
	return c, windows, receive(t, windows.next)
}

func visible(t *testing.T, v *shell.View, show bool) {
	t.Helper()
	call(t, v, controlPath+"visibility", encode(t, map[string]bool{"visible": show}), 204)
}

func checkProbe(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Method != http.MethodGet || r.Host != shell.ServerName || r.URL.RawQuery != "" || len(r.TLS.VerifiedChains) == 0 || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "" {
		t.Error("探活未使用受保护的只读请求")
	}
}

func pathReply(w http.ResponseWriter, path, epoch string) {
	json.NewEncoder(w).Encode(map[string]string{"path": path, "epoch": epoch})
}

func stream(t *testing.T, v *shell.View) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, v.URL()+"api/v1/events", nil)
	req.AddCookie(v.Cookie())
	req.Header.Set("Last-Event-ID", "cursor")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		t.Fatal("无法建立事件流")
	}
	t.Cleanup(func() { resp.Body.Close() })
	if line, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || line != "data: opened\n" {
		t.Fatal("没有收到旧路径的首帧")
	}
}

func holdStream(t *testing.T, w http.ResponseWriter, r *http.Request, closed chan struct{}) {
	if r.Header.Get("Last-Event-ID") != "cursor" {
		t.Error("切换前后事件游标未保留")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, "data: opened\n\n")
	w.(http.Flusher).Flush()
	<-r.Context().Done()
	close(closed)
}

func TestSwitchVerifiesBeforeClosingStreamsAndNeverReplays(t *testing.T) {
	root := makeRoot(t)
	g := deviceGrant()
	var local atomic.Bool
	local.Store(true)
	var goingHome atomic.Bool
	var writes, opens atomic.Int32
	onLAN := make(chan struct{})
	offLAN := make(chan struct{})
	verified := make(chan struct{})
	resumeLAN := make(chan struct{})
	lanClosed, directClosed := make(chan struct{}), make(chan struct{})
	sent := make(chan struct{})
	lan := root.server(false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ct0x/path":
			checkProbe(t, r)
			if goingHome.CompareAndSwap(true, false) {
				close(onLAN)
				select {
				case <-resumeLAN:
				case <-r.Context().Done():
					return
				}
			}
			pathReply(w, "lan", g.Epoch)
		case "/_ct0x/network":
			checkProbe(t, r)
			json.NewEncoder(w).Encode(g)
		case "/api/v1/events":
			holdStream(t, w, r, lanClosed)
		case "/api/v1/projects":
			writes.Add(1)
			b, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("Idempotency-Key") != "original" || string(b) != "{}" {
				t.Error("原写入或幂等键错误")
			}
			close(sent)
			<-r.Context().Done()
		case "/api/v1/conversations":
			io.WriteString(w, "lan")
		default:
			t.Error("局域网收到意料外的请求")
		}
	})
	direct := root.server(false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ct0x/path":
			checkProbe(t, r)
			select {
			case <-offLAN:
			default:
				close(offLAN)
			}
			select {
			case <-verified:
			case <-r.Context().Done():
				return
			}
			pathReply(w, "direct", g.Epoch)
		case "/api/v1/events":
			holdStream(t, w, r, directClosed)
		case "/api/v1/conversations":
			io.WriteString(w, "direct")
		case "/api/v1/lost":
			panic(http.ErrAbortHandler)
		case "/api/v1/projects":
			writes.Add(1)
			t.Error("回执不明的写入穿越了路径")
		default:
			t.Error("公网收到了配置同步或额外的请求")
		}
	})
	peer := newLoopPeer(direct.Listener.Addr().String())
	keys := testKeys{}
	h := pairedHost(t, root, lan.Listener.Addr().String(), keys, mesh.Grant{})
	c, _, v := pathClient(t, keys, network{
		valid: func(address string) bool { return local.Load() && loopback(address) },
		open: func(ctx context.Context, grant mesh.Grant) (meshNode, error) {
			if grant != g || local.Load() || opens.Add(1) != 1 {
				t.Error("公网配置或启动时机有误")
				return nil, unreachable
			}
			return peer, nil
		},
	}, h)
	if string(call(t, v, "api/v1/conversations", nil, 200)) != "lan" || current(t, v).Path != "lan" || opens.Load() != 0 {
		t.Fatal("未优先使用局域网")
	}
	registry, err := os.ReadFile(filepath.Join(c.dir, "hosts.json"))
	if err != nil {
		t.Fatal("缺少主机记录")
	}
	for _, body := range [][]byte{registry, call(t, v, controlPath+"status", nil, 200), call(t, v, "_client/state", nil, 200)} {
		for _, field := range []string{g.Epoch, g.Bootstrap, g.Name, g.Secret, g.Address} {
			if bytes.Contains(body, []byte(field)) {
				t.Fatal("网络配置泄露至非安全存储或网页")
			}
		}
	}
	call(t, v, "_ct0x/network", nil, 404)
	call(t, v, "_ct0x/path", nil, 404)
	call(t, v, "api/v1/../../_ct0x/network", nil, 403)
	stream(t, v)
	req, _ := http.NewRequestWithContext(t.Context(), "POST", v.URL()+"api/v1/projects", strings.NewReader("{}"))
	req.Header.Set("Origin", strings.TrimSuffix(v.URL(), "/"))
	req.Header.Set("Idempotency-Key", "original")
	req.AddCookie(v.Cookie())
	result := make(chan int, 1)
	go func() {
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			result <- 0
			return
		}
		resp.Body.Close()
		result <- resp.StatusCode
	}()
	receive(t, sent)
	local.Store(false)
	call(t, v, "api/v1/conversations", nil, 502)
	receive(t, offLAN)
	select {
	case <-lanClosed:
		t.Fatal("公网探活完成前断开了旧流")
	case <-result:
		t.Fatal("公网探活完成前中断了仍在等待回执的写入")
	default:
	}
	close(verified)
	receive(t, lanClosed)
	if receive(t, result) != 502 || current(t, v).Path != "direct" || string(call(t, v, "api/v1/conversations", nil, 200)) != "direct" {
		t.Fatal("新路径不可用或误确认了原写入")
	}
	stream(t, v)
	goingHome.Store(true)
	local.Store(true)
	call(t, v, "api/v1/lost", nil, 502)
	receive(t, onLAN)
	select {
	case <-directClosed:
		t.Fatal("局域网复核前切断了公网流")
	case <-peer.closed:
		t.Fatal("局域网复核前关停了公网")
	default:
	}
	close(resumeLAN)
	receive(t, directClosed)
	receive(t, peer.closed)
	if current(t, v).Path != "lan" || string(call(t, v, "api/v1/conversations", nil, 200)) != "lan" || writes.Load() != 1 || opens.Load() != 1 {
		t.Fatal("回到局域网后路径或写入次数不符")
	}
}

func TestNoUnauthorizedFallback(t *testing.T) {
	for _, mode := range []string{"unpaired", "no grant", "invalid grant", "wrong root", "pairing port", "403", "wrong path", "network denied", "network unavailable", "disabled", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			keys := testKeys{}
			if mode == "unpaired" {
				_, _, v := pathClient(t, keys, network{})
				visible(t, v, true)
				if current(t, v).Path != "" {
					t.Fatal("未配对时仍显示连接")
				}
				call(t, v, "api/v1/conversations", nil, 404)
				return
			}
			root := makeRoot(t)
			serverRoot := root
			if mode == "wrong root" {
				serverRoot = makeRoot(t)
			}
			grant := deviceGrant()
			if mode == "no grant" {
				grant = mesh.Grant{}
			}
			if mode == "invalid grant" {
				grant.Address = mesh.HostIP
			}
			var local atomic.Bool
			local.Store(mode != "no grant" && mode != "invalid grant")
			server := serverRoot.server(mode == "pairing port", func(w http.ResponseWriter, r *http.Request) {
				checkProbe(t, r)
				switch r.URL.Path {
				case "/_ct0x/path":
					switch mode {
					case "legacy":
						http.NotFound(w, r)
					case "403":
						http.Error(w, "已移除", 403)
					case "wrong path":
						pathReply(w, "direct", grant.Epoch)
					case "disabled":
						pathReply(w, "lan", "")
					case "network denied", "network unavailable":
						pathReply(w, "lan", grant.Epoch)
					default:
						t.Error("未认证时仍发送了探活")
					}
				case "/_ct0x/network":
					switch mode {
					case "disabled":
						json.NewEncoder(w).Encode(mesh.Grant{})
					case "network denied":
						http.Error(w, "已移除", 403)
					case "network unavailable":
						http.Error(w, "无法保存", 503)
					default:
						t.Error("未经局域网入口确认就同步网络配置")
					}
				case "/api/v1/conversations":
					io.WriteString(w, "lan")
				default:
					t.Error("收到意外路径")
				}
			})
			h := pairedHost(t, root, server.Listener.Addr().String(), keys, grant)
			_, _, v := pathClient(t, keys, network{valid: func(a string) bool { return local.Load() && loopback(a) }}, h)
			switch mode {
			case "disabled", "legacy", "network unavailable":
				if string(call(t, v, "api/v1/conversations", nil, 200)) != "lan" || current(t, v).Path != "lan" {
					t.Fatal("公网不可用导致局域网连接失效")
				}
			default:
				call(t, v, "api/v1/conversations", nil, 502)
				if s := current(t, v); s.Path != "unreachable" || s.PathError == "" {
					t.Fatal("未提示主机不可达")
				}
			}
			visible(t, v, false)
			local.Store(false)
			visible(t, v, true)
			call(t, v, "api/v1/conversations", nil, 502)
		})
	}
}

func TestDirectRequiresPeerIdentityAndEpoch(t *testing.T) {
	for _, mode := range []string{"wrong root", "pairing port", "wrong path", "wrong epoch", "missing epoch", "denied", "lost during probe"} {
		t.Run(mode, func(t *testing.T) {
			root := makeRoot(t)
			serverRoot := root
			if mode == "wrong root" {
				serverRoot = makeRoot(t)
			}
			keys := testKeys{}
			g := deviceGrant()
			peer := newLoopPeer("")
			server := serverRoot.server(mode == "pairing port", func(w http.ResponseWriter, r *http.Request) {
				checkProbe(t, r)
				if r.URL.Path != "/_ct0x/path" {
					t.Error("身份未验证便发出业务请求")
					return
				}
				switch mode {
				case "wrong path":
					pathReply(w, "lan", g.Epoch)
				case "wrong epoch":
					pathReply(w, "direct", rand.Text())
				case "missing epoch":
					io.WriteString(w, `{"path":"direct"}`)
				case "denied":
					http.Error(w, "已移除", 401)
				case "lost during probe":
					peer.online.Store(false)
					pathReply(w, "direct", g.Epoch)
				default:
					t.Error("身份不符时发出了探活")
				}
			})
			peer.address = server.Listener.Addr().String()
			h := pairedHost(t, root, "", keys, g)
			_, _, v := pathClient(t, keys, network{open: func(ctx context.Context, got mesh.Grant) (meshNode, error) {
				if got != g {
					t.Error("没有恢复当前设备的配置")
				}
				return peer, nil
			}}, h)
			call(t, v, "api/v1/conversations", nil, 502)
			if s := current(t, v); s.Path != "unreachable" || s.PathError == "" || peer.dials.Load() == 0 {
				t.Fatal("未按实际入口、纪元与设备身份拒绝直连")
			}
		})
	}
}

func TestVisibilityAndSwitchDiscardSupersededOpens(t *testing.T) {
	a, b := makeRoot(t), makeRoot(t)
	keys := testKeys{}
	grant := deviceGrant()
	first := pairedHost(t, a, "", keys, grant)
	second := pairedHost(t, b, b.service("second").Listener.Addr().String(), keys, mesh.Grant{})
	opened := make(chan *loopPeer, 3)
	release := make(chan struct{}, 3)
	var opens atomic.Int32
	var stop atomic.Bool
	links := network{open: func(ctx context.Context, g mesh.Grant) (meshNode, error) {
		if g != grant || opens.Add(1) > 3 {
			t.Error("其他主机复用了旧配置或重复启动")
			return nil, unreachable
		}
		peer := newLoopPeer("")
		peer.online.Store(false)
		immediate := stop.Load()
		opened <- peer
		if immediate {
			return peer, nil
		}
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			t.Error("未能完成已失效的启动")
		}
		return peer, nil
	}}
	_, windows, v := pathClient(t, keys, links, first, second)
	pending := receive(t, opened)
	for _, data := range []string{`{}`, `{"visible":1}`, `{"visible":true,"grant":true}`, `{"visible":false}{}`} {
		call(t, v, controlPath+"visibility", []byte(data), 400)
	}
	visible(t, v, false)
	stop.Store(true)
	visible(t, v, true)
	visible(t, v, true)
	live := receive(t, opened)
	release <- struct{}{}
	receive(t, pending.closed)
	if pending.dials.Load() != 0 || current(t, v).Path == "direct" {
		t.Fatal("过代探活被接受或把未知路径标为直连")
	}
	visible(t, v, false)
	receive(t, live.closed)
	call(t, v, "api/v1/conversations", nil, 502)
	if live.dials.Load() != 0 {
		t.Fatal("直连未建立时已拨号")
	}
	stop.Store(false)
	visible(t, v, true)
	late := receive(t, opened)
	call(t, v, controlPath+"switch", encode(t, map[string]string{"id": fingerprint(b.root.Raw)}), 204)
	other := receive(t, windows.next)
	release <- struct{}{}
	receive(t, late.closed)
	if string(call(t, other, "api/v1/conversations", nil, 200)) != "second" || current(t, other).Path != "lan" || opens.Load() != 3 {
		t.Fatal("换主机后继续复用了旧路径")
	}
}

func TestDirectRecoversFromDroppedProbeAfterForeground(t *testing.T) {
	root := makeRoot(t)
	g := deviceGrant()
	keys := testKeys{}
	h := pairedHost(t, root, "", keys, g)
	var probes atomic.Int32
	server := root.server(false, func(w http.ResponseWriter, r *http.Request) {
		checkProbe(t, r)
		switch r.URL.Path {
		case "/_ct0x/path":
			if probes.Add(1) == 1 {
				panic(http.ErrAbortHandler)
			}
			pathReply(w, "direct", g.Epoch)
		case "/api/v1/conversations":
			io.WriteString(w, "recovered")
		default:
			t.Error("直接连接请求了其他接口")
		}
	})
	peers := make(chan *loopPeer, 2)
	_, _, v := pathClient(t, keys, network{open: func(ctx context.Context, got mesh.Grant) (meshNode, error) {
		if got != g {
			t.Error("探活中断后更换了公网配置")
		}
		p := newLoopPeer(server.Listener.Addr().String())
		peers <- p
		return p, nil
	}}, h)
	call(t, v, "api/v1/conversations", nil, 502)
	first := receive(t, peers)
	if current(t, v).Path != "unreachable" {
		t.Fatal("探活中断后仍标为可达")
	}
	visible(t, v, false)
	receive(t, first.closed)
	visible(t, v, true)
	if string(call(t, v, "api/v1/conversations", nil, 200)) != "recovered" || current(t, v).Path != "direct" || probes.Load() != 2 {
		t.Fatal("前台恢复未重新验证原主机")
	}
	second := receive(t, peers)
	second.online.Store(false)
	if current(t, v).Path == "direct" {
		t.Fatal("目标直连消失后仍报告直连")
	}
	call(t, v, "api/v1/conversations", nil, 502)
	visible(t, v, false)
	receive(t, second.closed)
}

func TestLANGrantInterruptedDuringNetworkChange(t *testing.T) {
	for _, mode := range []string{"same epoch", "rotated", "disabled", "no grant"} {
		t.Run(mode, func(t *testing.T) {
			root := makeRoot(t)
			g := deviceGrant()
			epoch := g.Epoch
			switch mode {
			case "rotated":
				epoch = rand.Text()
			case "disabled":
				epoch = ""
			case "no grant":
				g = mesh.Grant{}
			}
			var local atomic.Bool
			local.Store(true)
			var reads, opens, writes atomic.Int32
			lan := root.server(false, func(w http.ResponseWriter, r *http.Request) {
				checkProbe(t, r)
				switch r.URL.Path {
				case "/_ct0x/path":
					pathReply(w, "lan", epoch)
				case "/_ct0x/network":
					reads.Add(1)
					w.Header().Set("Content-Length", "100")
					io.WriteString(w, `{"epoch":`)
					w.(http.Flusher).Flush()
					local.Store(false)
					panic(http.ErrAbortHandler)
				default:
					t.Error("断链的局域网收到了业务请求")
				}
			})
			direct := root.server(false, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/_ct0x/path":
					checkProbe(t, r)
					pathReply(w, "direct", g.Epoch)
				case "/api/v1/conversations":
					io.WriteString(w, "direct")
				case "/api/v1/projects":
					if r.Method != http.MethodPost || len(r.TLS.VerifiedChains) == 0 {
						t.Error("写入未使用已认证的设备连接")
					}
					writes.Add(1)
					panic(http.ErrAbortHandler)
				default:
					t.Error("在公网同步了配置或发送了其他请求")
				}
			})
			keys := testKeys{}
			h := pairedHost(t, root, lan.Listener.Addr().String(), keys, g)
			_, _, v := pathClient(t, keys, network{
				valid: func(a string) bool { return local.Load() && loopback(a) },
				open: func(ctx context.Context, got mesh.Grant) (meshNode, error) {
					opens.Add(1)
					if mode != "same epoch" || got != g {
						t.Error("中断后复用了未经同代确认的网络配置")
						return nil, unreachable
					}
					return newLoopPeer(direct.Listener.Addr().String()), nil
				},
			}, h)
			if mode == "same epoch" {
				if string(call(t, v, "api/v1/conversations", nil, 200)) != "direct" || current(t, v).Path != "direct" {
					t.Fatal("同步中断后未通过同代配置重新验证直连")
				}
				call(t, v, "api/v1/projects", []byte("{}"), 502)
				if writes.Load() != 1 || opens.Load() != 1 {
					t.Fatal("直连启动或写入次数错误")
				}
			} else {
				call(t, v, "api/v1/conversations", nil, 502)
			}
			visible(t, v, false)
			if reads.Load() != 1 {
				t.Fatal("未在第二次只读请求期间中断")
			}
			visible(t, v, true)
			if mode == "same epoch" {
				if string(call(t, v, "api/v1/conversations", nil, 200)) != "direct" || opens.Load() != 2 || writes.Load() != 1 {
					t.Fatal("前台恢复时丢失授权或重发写入")
				}
			} else {
				call(t, v, "api/v1/conversations", nil, 502)
				if opens.Load() != 0 || writes.Load() != 0 {
					t.Fatal("旧授权仍可组网")
				}
			}
		})
	}
}
