package mesh

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	et "github.com/easytier/easytier/easytier-go"
	"github.com/easytier/easytier/easytier-go/platform"
)

const virtualPort = ":8443"

var errUnavailable = errors.New("暂时无法直连，请检查引导节点和网络，或回到局域网")

//go:embed easytier.lock
var coreLock string

func matchesCore(core et.EmbeddedCoreInfo) bool {
	return core.EasyTierCommit+" "+core.SHA256 == strings.TrimSpace(coreLock)
}

type Node struct {
	host         *et.Host
	instance     *et.Instance
	server       bool
	network      *network
	closed       atomic.Bool
	stopWatching func()
	closeOnce    sync.Once
	closeErr     error
}

func Open(ctx context.Context, g Grant) (*Node, error) {
	addresses := func(context.Context) []netip.Addr {
		addrs, _ := net.InterfaceAddrs()
		var ips []netip.Addr
		for _, addr := range addrs {
			if prefix, err := netip.ParsePrefix(addr.String()); err == nil && public(prefix.Addr()) {
				ips = append(ips, prefix.Addr())
			}
		}
		return ips
	}
	var ips []netip.Addr
	if g.Address == HostIP && ctx.Err() == nil {
		ips = addresses(ctx)
	}
	n, err := open(ctx, g, tcpSockets{}, ips)
	if err == nil && n.server {
		n.watchAddresses(ips, 10*time.Second, addresses)
	}
	return n, err
}

func (n *Node) watchAddresses(initial []netip.Addr, interval time.Duration, addresses func(context.Context) []netip.Addr) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	n.stopWatching = func() {
		cancel()
		<-done
	}
	current := n.network.mappings(initial)
	go func() {
		defer close(done)
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if n.closed.Load() {
				return
			}
			next := n.network.mappings(addresses(ctx))
			if n.closed.Load() {
				return
			}
			if slices.Equal(current, next) {
				continue
			}
			if n.instance.UpdateEnvironment(ctx, platform.EnvironmentSnapshot{MappedListeners: next}) == nil {
				current = next
			}
		}
	}()
}

func open(ctx context.Context, g Grant, sockets platform.SocketFactory, ips []netip.Addr) (*Node, error) {
	e, err := validate(g)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !matchesCore(et.CoreInfo()) {
		return nil, errors.New("公网组件版本不匹配，已停止连接")
	}

	nw := &network{endpoints: e, sockets: sockets, live: make(map[*wire]struct{})}
	n := &Node{server: g.Address == HostIP, network: nw}
	svc := platform.Services{Sockets: nw, DNS: nw, Environment: nw}
	if n.server {
		mapped, err := nw.prepare(ctx, ips)
		if err != nil {
			return nil, errors.New("无法启动公网直连监听")
		}
		svc.Snapshot.MappedListeners = mapped
	}
	n.host, err = et.New(ctx, et.Options{Platform: svc})
	if err == nil {
		n.instance, err = n.host.CreateInstanceTOML(ctx, "ct0x", "", nw.config(g, svc.Snapshot.MappedListeners))
	}
	if err == nil {
		err = n.instance.Start(ctx)
	}
	if err != nil || ctx.Err() != nil {
		n.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("无法启动公网直连")
	}
	return n, nil
}

func (nw *network) config(g Grant, mapped []string) string {
	var listeners, stun []string
	if nw.listener != nil {
		listeners = []string{"tcp://" + nw.listener.Addr().String()}
	}
	for _, s := range nw.stun {
		stun = append(stun, s.String())
	}
	list := func(items []string) string {
		var fields []string
		for _, item := range items {
			fields = append(fields, fmt.Sprintf("%q", item))
		}
		return "[" + strings.Join(fields, ", ") + "]"
	}
	return fmt.Sprintf(`hostname = "ct0x"
ipv4 = "%s/24"
listeners = %s
mapped_listeners = %s
stun_servers = []
tcp_stun_servers = %s
stun_servers_v6 = []
[network_identity]
network_name = %q
network_secret = %q
[[peer]]
uri = %q
[flags]
no_tun = true
enable_encryption = true
enable_ipv6 = false
disable_upnp = true
bind_device = false
disable_p2p = false
lazy_p2p = false
latency_first = false
p2p_only = true
disable_relay_data = true
relay_network_whitelist = ""
relay_all_peer_rpc = false
disable_tcp_hole_punching = false
disable_udp_hole_punching = true
disable_sym_hole_punching = true
enable_exit_node = false
proxy_forward_by_system = false
enable_kcp_proxy = false
enable_quic_proxy = false
disable_kcp_input = true
disable_quic_input = true
disable_relay_kcp = true
disable_relay_quic = true
enable_udp_broadcast_relay = false
`, g.Address, list(listeners), list(mapped), list(stun), g.Name, g.Secret, g.Bootstrap)
}

func (n *Node) Close() error {
	if n == nil {
		return nil
	}
	n.closeOnce.Do(func() {
		n.closed.Store(true)
		if n.stopWatching != nil {
			n.stopWatching()
		}
		if n.host != nil && n.host.Close(context.Background()) != nil {
			n.closeErr = errors.New("公网直连未正常关闭")
		}
		if n.network != nil && n.network.listener != nil {
			n.network.listener.Close()
		}
	})
	return n.closeErr
}

func (n *Node) Listen() (net.Listener, error) {
	if n == nil || !n.server || n.closed.Load() {
		return nil, net.ErrClosed
	}
	l, err := n.instance.Listen("tcp4", virtualPort)
	if err != nil {
		return nil, errors.New("无法监听公网虚拟端口")
	}
	return l, nil
}

func (n *Node) Dial(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !n.Direct(ctx) {
		return nil, errUnavailable
	}
	c, err := n.instance.Dial(ctx, "tcp4", HostIP+virtualPort)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errUnavailable
	}
	if !n.Direct(ctx) {
		c.Close()
		return nil, errUnavailable
	}
	return c, nil
}

func (n *Node) Direct(ctx context.Context) bool {
	if n == nil || n.server || n.instance == nil || n.closed.Load() || ctx.Err() != nil {
		return false
	}
	routes, err := n.instance.ListRoute(ctx)
	if err != nil {
		return false
	}
	ip := netip.MustParseAddr(HostIP).As4()
	var target uint32
	for _, r := range routes {
		if r.GetIpv4Addr().GetAddress().GetAddr() != binary.BigEndian.Uint32(ip[:]) {
			continue
		}
		if target != 0 || r.GetCost() != 1 || r.GetPeerId() != r.GetNextHopPeerId() || r.GetPeerId() == 0 {
			return false
		}
		target = r.GetPeerId()
	}
	if target == 0 {
		return false
	}
	peers, err := n.instance.ListPeer(ctx)
	if err != nil || ctx.Err() != nil || n.closed.Load() {
		return false
	}
	for _, p := range peers {
		if p.GetPeerId() != target {
			continue
		}
		for _, c := range p.GetConns() {
			if c.GetPeerId() == target && !c.GetIsClosed() && n.network.connected(c.GetMyPeerId(), target) {
				return true
			}
		}
	}
	return false
}
