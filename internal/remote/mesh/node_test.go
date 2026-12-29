package mesh

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	et "github.com/easytier/easytier/easytier-go"
	"github.com/easytier/easytier/easytier-go/platform"
)

func TestPinnedCore(t *testing.T) {
	actual := et.CoreInfo()
	if !matchesCore(actual) || len(actual.EasyTierCommit) != 40 || len(actual.SHA256) != 64 {
		t.Fatal("unverified embedded core")
	}
	other := actual
	other.SHA256 = strings.Repeat("0", 64)
	if matchesCore(other) {
		t.Fatal("accepted unexpected wasm")
	}
	other = actual
	other.EasyTierCommit = strings.Repeat("0", 40)
	if matchesCore(other) {
		t.Fatal("accepted unexpected revision")
	}
}

type loopback struct {
	discovery net.Listener
	bootstrap *net.TCPAddr
	server    *net.TCPAddr
	public    netip.Addr
	peer      netip.Addr
	stun      []netip.AddrPort
	punch     chan netip.AddrPort
	direct    atomic.Int32
	probes    atomic.Int32
	joined    atomic.Int32
}

type loopConn struct {
	net.Conn
	remote net.Addr
}

func (c loopConn) RemoteAddr() net.Addr { return c.remote }

type loopListener struct {
	net.Listener
	addr *net.TCPAddr
	peer netip.Addr
}

func (l loopListener) Addr() net.Addr { return l.addr }

func (l loopListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	a := *c.RemoteAddr().(*net.TCPAddr)
	a.IP = l.peer.AsSlice()
	return loopConn{c, &a}, nil
}

func (l *loopback) ListenTCP(_ context.Context, o platform.TCPListenOptions) (net.Listener, error) {
	if l.discovery != nil && o.Purpose == platform.TCPListenDirect {
		return l.discovery, nil
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	if o.Purpose != platform.TCPListenDirect {
		return ln, nil
	}
	actual := ln.Addr().(*net.TCPAddr)
	addr := *o.Bind.LocalAddr
	l.server = actual
	addr.Port = actual.Port
	return loopListener{ln, &addr, l.peer}, nil
}

func (l *loopback) ConnectTCP(ctx context.Context, o platform.TCPConnectOptions) (net.Conn, error) {
	addr, ok := tcpAddress(o.RemoteAddr)
	if !ok {
		return nil, errDenied
	}
	var actual *net.TCPAddr
	switch {
	case o.Purpose == platform.TCPConnectManual && addr == netip.MustParseAddrPort("9.9.9.9:11010"):
		actual = l.bootstrap
		l.joined.Add(1)
	case o.Purpose == platform.TCPConnectDirect && l.server != nil && addr.Addr() == l.peer && int(addr.Port()) == l.server.Port:
		actual = l.server
		l.direct.Add(1)
	case o.Purpose == platform.TCPConnectSTUNProbe && len(l.stun) == 2 && (addr == l.stun[0] || addr == l.stun[1]):
		l.probes.Add(1)
		return l.probe(ctx, o)
	case o.Purpose == platform.TCPConnectHolePunch && l.punch != nil:
		select {
		case l.punch <- addr:
		default:
		}
	}
	if actual == nil || !actual.IP.IsLoopback() {
		return nil, errDenied
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", actual.String())
	if err != nil {
		return nil, err
	}
	return loopConn{c, o.RemoteAddr}, nil
}

func (l *loopback) BindUDP(context.Context, platform.UDPBindOptions) (net.PacketConn, error) {
	return nil, errDenied
}

func (l *loopback) probe(ctx context.Context, o platform.TCPConnectOptions) (net.Conn, error) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	c, err := (&net.Dialer{LocalAddr: o.Bind.LocalAddr}).DialContext(ctx, "tcp4", ln.Addr().String())
	if err != nil {
		return nil, err
	}
	server, err := ln.Accept()
	if err != nil {
		c.Close()
		return nil, err
	}
	go func() {
		defer server.Close()
		server.SetDeadline(time.Now().Add(3 * time.Second))
		var msg [32]byte
		if _, err := io.ReadFull(server, msg[:20]); err != nil {
			return
		}
		msg[0], msg[3], msg[21], msg[23], msg[25] = 1, 12, 1, 8, 1
		binary.BigEndian.PutUint16(msg[26:], uint16(server.RemoteAddr().(*net.TCPAddr).Port))
		copy(msg[28:], l.public.AsSlice())
		server.Write(msg[:])
	}()
	return loopConn{c, o.RemoteAddr}, nil
}

func startBootstrap(t *testing.T) *net.TCPAddr {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	return serveBootstrap(t, listener)
}

func serveBootstrap(t *testing.T, listener net.Listener) *net.TCPAddr {
	t.Helper()
	ctx := t.Context()
	started := time.Now()
	t.Cleanup(func() { listener.Close() })
	discovery := &loopback{discovery: listener}
	boot, err := et.New(ctx, et.Options{Platform: platform.Services{Sockets: discovery, DNS: &network{}, Environment: &network{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := boot.Close(context.Background()); err != nil {
			t.Error("bootstrap close failed")
		}
	})
	cfg := `hostname="bootstrap"
ipv4="10.134.56.3/24"
listeners=["tcp://` + listener.Addr().String() + `"]
stun_servers=[]
tcp_stun_servers=[]
stun_servers_v6=[]
[network_identity]
network_name="bootstrap"
network_secret="` + newGrant().Secret + `"
[flags]
no_tun=true
disable_tcp_hole_punching=true
disable_udp_hole_punching=true
disable_p2p=false
disable_upnp=true
`
	i, err := boot.CreateInstanceTOML(ctx, "bootstrap", "", cfg)
	if err != nil {
		t.Fatal("bootstrap creation failed")
	}
	if err := i.Start(ctx); err != nil {
		t.Fatal("bootstrap startup failed")
	}
	t.Logf("引导节点就绪，用时 %s", time.Since(started))
	return listener.Addr().(*net.TCPAddr)
}

func openPair(t *testing.T, ctx context.Context, bootstrap *net.TCPAddr, stun string) (*Node, *Node, *loopback, *loopback) {
	t.Helper()
	g := newGrant()
	g.STUN = stun
	return openPairWithGrant(t, ctx, bootstrap, g, stun == "")
}

func openPairWithGrant(t *testing.T, ctx context.Context, bootstrap *net.TCPAddr, g Grant, direct bool) (*Node, *Node, *loopback, *loopback) {
	t.Helper()
	e, err := validate(g)
	if err != nil {
		t.Fatal(err)
	}
	hIP, dIP := netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("8.8.4.4")
	hostnet := &loopback{bootstrap: bootstrap, public: hIP, peer: dIP, stun: e.stun, punch: make(chan netip.AddrPort, 1)}
	host, err := open(ctx, g, hostnet, []netip.Addr{hIP})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
	})
	clientnet := &loopback{bootstrap: bootstrap, public: dIP, peer: hIP, stun: e.stun, punch: make(chan netip.AddrPort, 1)}
	if direct {
		clientnet.server = hostnet.server
	}
	g.Address = "10.134.56.2"
	device, err := open(ctx, g, clientnet, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := device.Close(); err != nil {
			t.Error(err)
		}
	})
	return host, device, hostnet, clientnet
}

func TestWASMDirect(t *testing.T) {
	bootstrap := startBootstrap(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	start, done := context.WithCancel(ctx)
	defer done()
	host, device, _, clientnet := openPair(t, start, bootstrap, "")
	done()
	if l, err := device.Listen(); err == nil {
		l.Close()
		t.Fatal("client listening")
	}
	if c, err := host.Dial(ctx); err == nil {
		c.Close()
		t.Fatal("host dialing")
	}
	ln, err := host.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for !device.Direct(ctx) {
		select {
		case <-ctx.Done():
			t.Fatalf("no direct route, bootstrap %d, automatic attempts %d", clientnet.joined.Load(), clientnet.direct.Load())
		case <-time.After(200 * time.Millisecond):
		}
	}
	if clientnet.direct.Load() == 0 {
		t.Fatal("missing automatic discovery")
	}
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			io.CopyN(c, c, 4)
		}
	}()
	c, err := device.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	var got [4]byte
	if _, err := io.ReadFull(c, got[:]); err != nil || string(got[:]) != "ping" {
		t.Fatal("missing direct echo", err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	if device.Direct(ctx) || len(device.host.Instances()) != 0 {
		t.Fatal("device still active after close")
	}
	if _, err := device.Dial(ctx); err == nil {
		t.Fatal("closed device dialing")
	}
	if err := host.Close(); err != nil || len(host.host.Instances()) != 0 {
		t.Fatal("host still active after close")
	}
}

func TestWASMTCPPunch(t *testing.T) {
	bootstrap := startBootstrap(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	_, device, hostnet, clientnet := openPair(t, ctx, bootstrap, "1.1.1.1:3478,1.0.0.1:3478")
	for _, side := range []*loopback{hostnet, clientnet} {
		select {
		case addr := <-side.punch:
			if addr.Addr() != side.peer || addr.Port() < 1024 {
				t.Fatal("invalid punch destination")
			}
		case <-ctx.Done():
			t.Fatalf("missing TCP hole punch, bootstrap %d/%d, probes %d/%d", hostnet.joined.Load(), clientnet.joined.Load(), hostnet.probes.Load(), clientnet.probes.Load())
		}
	}
	if device.Direct(ctx) {
		t.Fatal("reported direct while hole punch was refused")
	}
	if c, err := device.Dial(ctx); err == nil {
		c.Close()
		t.Fatal("sent business via bootstrap")
	}
}
