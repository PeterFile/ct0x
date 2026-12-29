package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	et "github.com/easytier/easytier/easytier-go"
	"github.com/easytier/easytier/easytier-go/platform"
	"github.com/easytier/easytier/easytier-go/proto/common"
)

func TestRelayGrant(t *testing.T) {
	g := newGrant()
	g.Relay = true
	g.STUN = "8.8.8.8:3478"
	if Validate(g) == nil {
		t.Fatal("accepted old STUN alongside relay")
	}
	g.STUN = ""
	for _, enabled := range []bool{false, true} {
		g.Relay = enabled
		e, err := validate(g)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(g)
		if err != nil || bytes.Contains(b, []byte(`"relay"`)) != enabled {
			t.Fatal("invalid relay grant encoding")
		}
		cfg := (&network{endpoints: e}).config(g, nil)
		if strings.Count(cfg, "[[peer]]") != 1 || strings.Count(cfg, g.Bootstrap) != 1 || strings.Contains(cfg, "p2p_only = true") == enabled || strings.Contains(cfg, "p2p_only = false") != enabled {
			t.Fatal("wrong peer or relay mode")
		}
		for _, field := range []string{"disable_relay_data = true", "tcp_stun_servers = []", "stun_servers = []", "stun_servers_v6 = []", "enable_encryption = true", "enable_exit_node = false"} {
			if !strings.Contains(cfg, field) {
				t.Errorf("missing %s", field)
			}
		}
	}
}

func TestRelayRoute(t *testing.T) {
	const host = 0x0a863801
	route := func(peer, next, ip uint32, cost int32) *et.Route {
		return &et.Route{PeerId: peer, NextHopPeerId: next, Cost: cost, Ipv4Addr: &common.Ipv4Inet{Address: &common.Ipv4Addr{Addr: ip}}}
	}
	c := route(3, 3, 0, 1)
	c.FeatureFlag = &common.PeerFeatureFlag{IsPublicServer: true}
	a, b := route(1, 3, host, 2), route(2, 3, host+1, 2)
	peers := []*et.Route{a, b, c}
	if endpointRoute(peers, false, 0) != a || endpointRoute(peers, false, 1) != a || endpointRoute(peers, true, 2) != b {
		t.Fatal("valid relay route rejected")
	}
	if endpointRoute(peers, false, 2) != nil || endpointRoute(peers, true, 1) != nil || endpointRoute(peers, true, 3) != nil {
		t.Fatal("wrong endpoint role")
	}
	for _, bad := range [][]*et.Route{
		{a}, {a, c, c}, {a, b, c, route(4, 4, host, 1)}, {a, route(3, 3, host+2, 1)},
		{route(1, 3, host, 3), c}, {route(1, 3, host, 1), c}, {route(1, 4, host, 2), b, c},
		{route(1, 1, host, 2), c}, {route(0, 3, host, 2), c}, {route(1, 0, host, 2), c},
	} {
		if endpointRoute(bad, false, 0) != nil {
			t.Fatal("accepted ambiguous, chained or unauthorized route")
		}
	}
	c.FeatureFlag.DisableRelayData = true
	if endpointRoute(peers, false, 0) != nil {
		t.Fatal("relay refused forwarding")
	}
}

func TestRelayFrames(t *testing.T) {
	e, err := validate(newGrant())
	if err != nil {
		t.Fatal(err)
	}
	nw := &network{endpoints: e, sockets: &attempts{}, live: make(map[*wire]struct{})}
	nw.relay = func(ctx context.Context, peer uint32) path {
		if peer != 2 {
			return path{}
		}
		return path{peer, nw.connected(1, peer, 3)}
	}
	o := platform.TCPConnectOptions{Purpose: platform.TCPConnectManual, RemoteAddr: net.TCPAddrFromAddrPort(e.bootstrap)}
	conn, err := nw.ConnectTCP(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := nw.ConnectTCP(t.Context(), o); err == nil {
		t.Fatal("second manual socket accepted")
	}
	w := conn.(*wire)
	raw := w.Conn.(*recordingConn)
	local, remote := packet(2, 1, 0), packet(2, 3, 0)
	tx, rx := packet(1, 1, 2), packet(1, 2, 1)
	bad := func(data []byte) []byte {
		var invalid []byte
		for _, kind := range []byte{10, 11, 12, 16, 17, 18, 19} {
			frame := bytes.Clone(data)
			frame[12] = kind
			invalid = append(invalid, frame...)
		}
		for _, flags := range []byte{0, 3, 5} {
			frame := bytes.Clone(data)
			frame[13] = flags
			invalid = append(invalid, frame...)
		}
		frame := bytes.Clone(data)
		frame[14] = 2
		return append(invalid, frame...)
	}
	raw.input = bytes.NewReader(bytes.Join([][]byte{remote, bad(rx), packet(1, 3, 1), packet(1, 2, 4), packet(1, 4, 1), rx}, nil))
	if _, err := w.Write(bytes.Join([][]byte{tx, local, tx}, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(w, make([]byte, len(remote))); err != nil {
		t.Fatal(err)
	}
	if nw.connected(1, 3, 3) != nil || nw.connected(1, 2, 4) != nil || nw.connected(1, 2, 3) != w {
		t.Fatal("confused manual socket with direct peer or unrelated gateway")
	}
	if _, err := w.Write(bytes.Join([][]byte{bad(tx), packet(1, 1, 3), packet(1, 4, 2), packet(1, 1, 4), tx}, nil)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw.sent.Bytes(), append(local, tx...)) {
		t.Fatal("wrong frames sent to relay")
	}
	got, err := io.ReadAll(w)
	if err != nil || !bytes.Equal(got, rx) {
		t.Fatal("wrong frames accepted from relay")
	}
	if nw.connected(1, 2, 3) != nil {
		t.Fatal("closed relay still authorized")
	}
}

func TestWASMDirectPreferredWithRelay(t *testing.T) {
	bootstrap := startBootstrap(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	g := newGrant()
	g.Relay = true
	_, device, _, clientnet := openPairWithGrant(t, ctx, bootstrap, g, true)
	for device.Path(ctx) != "direct" {
		select {
		case <-ctx.Done():
			t.Fatal("did not prefer direct path")
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !device.Direct(ctx) || clientnet.direct.Load() == 0 {
		t.Fatal("missing direct peer")
	}
}
