package mesh

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/easytier/easytier/easytier-go/platform"
)

type observedCandidates struct {
	*loopback
	stale atomic.Bool
}

func (c *observedCandidates) ConnectTCP(ctx context.Context, o platform.TCPConnectOptions) (net.Conn, error) {
	if o.Purpose == platform.TCPConnectDirect {
		if addr, ok := tcpAddress(o.RemoteAddr); !ok || addr.Addr() != c.peer {
			c.stale.Store(true)
		}
	}
	return c.loopback.ConnectTCP(ctx, o)
}

func TestWASMHostAddressRefresh(t *testing.T) {
	bootstrap := startBootstrap(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	g := newGrant()
	hostnet := &loopback{bootstrap: bootstrap, peer: netip.MustParseAddr("8.8.4.4")}
	start, started := context.WithCancel(ctx)
	host, err := open(start, g, hostnet, nil)
	started()
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	changes := make(chan []netip.Addr)
	stopped := make(chan struct{})
	host.watchAddresses(nil, 20*time.Millisecond, func(lifetime context.Context) []netip.Addr {
		select {
		case ips := <-changes:
			if ips == nil {
				<-lifetime.Done()
				close(stopped)
			}
			return ips
		case <-lifetime.Done():
			return nil
		}
	})
	change := func(ips []netip.Addr) {
		t.Helper()
		select {
		case changes <- ips:
		case <-ctx.Done():
			t.Fatal("address refresh stopped")
		}
	}

	for i, raw := range []string{"8.8.8.8", "1.1.1.1"} {
		ip := netip.MustParseAddr(raw)
		change([]netip.Addr{ip, netip.MustParseAddr("192.168.1.1"), ip})
		change([]netip.Addr{ip})

		clientnet := &observedCandidates{loopback: &loopback{bootstrap: bootstrap, server: hostnet.server, peer: ip}}
		g.Address = []string{"10.134.56.2", "10.134.56.4"}[i]
		device, err := open(ctx, g, clientnet, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer device.Close()
		for !device.Direct(ctx) {
			select {
			case <-ctx.Done():
				t.Fatalf("could not discover host after address change %d", i+1)
			case <-time.After(200 * time.Millisecond):
			}
		}
		if err := device.Close(); err != nil {
			t.Fatal(err)
		}
		if clientnet.direct.Load() == 0 || clientnet.stale.Load() {
			t.Fatalf("unexpected physical target after address change %d", i+1)
		}
	}

	change(nil)
	if err := host.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("address refresh still running after close")
	}
}
