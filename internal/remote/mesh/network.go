package mesh

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"

	"github.com/easytier/easytier/easytier-go/platform"
	"github.com/easytier/easytier/easytier-go/platform/netstd"
)

var errDenied = errors.New("公网连接不符合授权限制")

type tcpSockets struct{ netstd.SocketFactory }

func (tcpSockets) ListenTCP(ctx context.Context, o platform.TCPListenOptions) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp4", o.Bind.LocalAddr.String())
}

type network struct {
	endpoints
	sockets  platform.SocketFactory
	listener net.Listener
	relay    func(context.Context, uint32) path
	mu       sync.Mutex
	manual   *wire
	live     map[*wire]struct{}
}

func (nw *network) prepare(ctx context.Context, ips []netip.Addr) ([]string, error) {
	ln, err := nw.sockets.ListenTCP(ctx, platform.TCPListenOptions{
		Bind:    platform.TCPBindOptions{LocalAddr: &net.TCPAddr{IP: net.IPv4zero}},
		Purpose: platform.TCPListenDirect,
	})
	if err != nil {
		return nil, err
	}
	addr, ok := tcpAddress(ln.Addr())
	if !ok || addr.Port() < 1024 {
		ln.Close()
		return nil, errDenied
	}
	nw.listener = ln
	return nw.mappings(ips), nil
}

func (nw *network) mappings(ips []netip.Addr) []string {
	addr, _ := tcpAddress(nw.listener.Addr())
	var mapped []string
	for _, ip := range ips {
		if nw.candidate(ip) {
			mapped = append(mapped, "tcp://"+netip.AddrPortFrom(ip, addr.Port()).String())
		}
	}
	slices.Sort(mapped)
	return slices.Compact(mapped)
}

func tcpAddress(addr net.Addr) (netip.AddrPort, bool) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || tcp == nil || tcp.Zone != "" || tcp.Port < 0 || tcp.Port > 65535 || tcp.IP.To4() == nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(tcp.AddrPort().Addr().Unmap(), uint16(tcp.Port)), true
}

func (nw *network) ConnectTCP(ctx context.Context, o platform.TCPConnectOptions) (net.Conn, error) {
	remote, ok := tcpAddress(o.RemoteAddr)
	if !ok || remote.Port() == 0 || o.Bind.Context.IPVersion == platform.IPVersionV6 {
		return nil, errDenied
	}
	local, bound := tcpAddress(o.Bind.LocalAddr)
	if o.Bind.LocalAddr != nil && (!bound || !local.Addr().IsUnspecified() || local.Port() != 0 && local.Port() < 1024) {
		return nil, errDenied
	}
	switch o.Purpose {
	case platform.TCPConnectManual:
		if remote != nw.bootstrap || local.Port() != 0 {
			return nil, errDenied
		}
	case platform.TCPConnectSTUNProbe:
		if !slices.Contains(nw.stun, remote) {
			return nil, errDenied
		}
	case platform.TCPConnectDirect:
		if nw.listener != nil || !nw.candidate(remote.Addr()) || remote.Port() < 1024 || local.Port() != 0 {
			return nil, errDenied
		}
	case platform.TCPConnectHolePunch:
		if len(nw.stun) == 0 || !nw.candidate(remote.Addr()) || remote.Port() < 1024 || local.Port() < 1024 {
			return nil, errDenied
		}
	default:
		return nil, errDenied
	}

	c, err := nw.sockets.ConnectTCP(ctx, o)
	if err != nil {
		return nil, err
	}
	if real, ok := tcpAddress(c.RemoteAddr()); !ok || real != remote {
		c.Close()
		return nil, errDenied
	}
	w := &wire{Conn: c, network: nw, purpose: o.Purpose}
	if o.Purpose == platform.TCPConnectManual && nw.relay != nil {
		nw.mu.Lock()
		defer nw.mu.Unlock()
		if nw.manual != nil {
			c.Close()
			return nil, errDenied
		}
		nw.manual = w
	}
	return w, nil
}

func (nw *network) ListenTCP(ctx context.Context, o platform.TCPListenOptions) (net.Listener, error) {
	addr, ok := tcpAddress(o.Bind.LocalAddr)
	if !ok || !addr.Addr().IsUnspecified() || o.Bind.Context.IPVersion == platform.IPVersionV6 {
		return nil, errDenied
	}
	switch o.Purpose {
	case platform.TCPListenDirect:
		if nw.listener != nil && o.Bind.LocalAddr.String() == nw.listener.Addr().String() {
			return directListener{nw.listener, nw}, nil
		}
	case platform.TCPListenHolePunch:
		if len(nw.stun) > 0 && (addr.Port() == 0 || addr.Port() >= 1024) {
			ln, err := nw.sockets.ListenTCP(ctx, o)
			if err != nil {
				return nil, err
			}
			return directListener{ln, nw}, nil
		}
	case platform.TCPListenPortLease:
		if addr.Port() == 0 {
			o.Bind.LocalAddr = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
			return nw.sockets.ListenTCP(ctx, o)
		}
	}
	return nil, errDenied
}

type directListener struct {
	net.Listener
	nw *network
}

func (l directListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		addr, ok := tcpAddress(c.RemoteAddr())
		if ok && addr.Port() >= 1024 && l.nw.candidate(addr.Addr()) {
			return &wire{Conn: c, network: l.nw, purpose: platform.TCPConnectDirect}, nil
		}
		c.Close()
	}
}

func (*network) BindUDP(context.Context, platform.UDPBindOptions) (net.PacketConn, error) {
	return nil, errDenied
}

func (*network) LookupIP(_ context.Context, q platform.DNSQuery) ([]netip.Addr, error) {
	addr, err := netip.ParseAddr(q.Host)
	if err != nil || !public(addr) {
		return nil, errDenied
	}
	return []netip.Addr{addr}, nil
}

func (*network) LookupTXT(context.Context, platform.DNSQuery) (string, error) {
	return "", errDenied
}

func (*network) LookupSRV(context.Context, platform.DNSQuery) ([]*net.SRV, error) {
	return nil, errDenied
}

func (*network) LocalAddrForRemote(context.Context, *net.UDPAddr, platform.SocketContext) (net.Addr, error) {
	return nil, errDenied
}
