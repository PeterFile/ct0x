package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"testing/iotest"
	"time"

	"github.com/easytier/easytier/easytier-go/platform"
)

type recordingConn struct {
	net.Conn
	input  io.Reader
	sent   bytes.Buffer
	remote *net.TCPAddr
}

func (c *recordingConn) Read(p []byte) (int, error)     { return c.input.Read(p) }
func (c *recordingConn) Write(p []byte) (int, error)    { return c.sent.Write(p) }
func (c *recordingConn) RemoteAddr() net.Addr           { return c.remote }
func (*recordingConn) SetReadDeadline(time.Time) error  { return nil }
func (*recordingConn) SetWriteDeadline(time.Time) error { return nil }
func (*recordingConn) Close() error                     { return nil }

func packet(kind byte, from, to uint32) []byte {
	b := make([]byte, 25)
	binary.LittleEndian.PutUint32(b, 21)
	binary.LittleEndian.PutUint32(b[4:], from)
	binary.LittleEndian.PutUint32(b[8:], to)
	b[12], b[13], b[14] = kind, 1, 1
	binary.LittleEndian.PutUint32(b[16:], 5)
	copy(b[20:], "hello")
	return b
}

func TestBootstrapFrames(t *testing.T) {
	first, last := packet(8, 1, 2), packet(9, 2, 1)
	for k := 0; k < 256; k++ {
		mixed := bytes.Join([][]byte{first, packet(byte(k), 1, 2), last}, nil)
		var expected []byte
		var fail bool
		switch k {
		case 2, 4, 5, 8, 9, 13, 14, 15, 20, 21:
			expected = mixed
		case 1, 10, 11, 12, 16, 17, 18, 19:
			expected = bytes.Join([][]byte{first, last}, nil)
		default:
			expected = first
			fail = true
		}
		for _, split := range []int{1, 3, 4, 12, 19, 20, 24, 25, 26, len(mixed)} {
			raw := &recordingConn{input: iotest.OneByteReader(bytes.NewReader(mixed))}
			guard := &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectManual}
			var err error
			for off := 0; off < len(mixed) && err == nil; off += split {
				_, err = guard.Write(mixed[off:min(off+split, len(mixed))])
				if raw.sent.Len()%25 != 0 {
					t.Fatal("released an incomplete frame")
				}
			}
			if (err != nil) != fail || !bytes.Equal(raw.sent.Bytes(), expected) {
				t.Fatalf("outbound kind=%d split=%d sent=%d error=%v", k, split, raw.sent.Len(), err)
			}
			guard = &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectManual}
			got, err := io.ReadAll(guard)
			if (err != nil) != fail || !bytes.Equal(got, expected) {
				t.Fatalf("inbound kind=%d split=%d got=%d error=%v", k, split, len(got), err)
			}
		}
	}
	for _, size := range []uint32{0, 1, 15, 4097, 65536, 0xffffffff} {
		b := packet(2, 1, 0)
		binary.LittleEndian.PutUint32(b, size)
		raw := &recordingConn{input: bytes.NewReader(b)}
		out := &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectManual}
		if _, err := out.Write(b); err == nil || raw.sent.Len() != 0 {
			t.Errorf("outbound malformed size %d", size)
		}
		in := &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectManual}
		if got, err := io.ReadAll(in); err == nil || len(got) != 0 {
			t.Errorf("inbound malformed size %d", size)
		}
	}
}

func TestOnlyDirectPeerData(t *testing.T) {
	local, peer := packet(2, 1, 0), packet(2, 2, 0)
	accepted := packet(1, 1, 2)
	forwarded, exit, plain := bytes.Clone(accepted), bytes.Clone(accepted), bytes.Clone(accepted)
	forwarded[14] = 2
	exit[13] |= 4
	plain[13] = 0
	raw := &recordingConn{input: bytes.NewReader(bytes.Join([][]byte{peer, packet(1, 3, 1), packet(1, 2, 3), packet(1, 2, 1)}, nil))}
	c := &wire{Conn: raw, network: &network{live: make(map[*wire]struct{})}, purpose: platform.TCPConnectDirect}
	if _, err := c.Write(append(local, accepted...)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(peer))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, peer) {
		t.Fatal("missing handshake", err)
	}
	if _, err := c.Write(bytes.Join([][]byte{forwarded, exit, plain, packet(1, 1, 3), packet(1, 3, 2), accepted}, nil)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw.sent.Bytes(), append(local, accepted...)) {
		t.Fatal("unauthorized or missing outbound data")
	}
	got, err := io.ReadAll(c)
	if err != nil || !bytes.Equal(got, packet(1, 2, 1)) {
		t.Fatal("unauthorized or missing inbound data")
	}
}

func TestSTUNBindingOnly(t *testing.T) {
	request := []byte{0, 1, 0, 0, 0x21, 0x12, 0xa4, 0x42, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	response := append(bytes.Clone(request), make([]byte, 12)...)
	response[0], response[3] = 1, 12
	for _, bad := range []int{-1, 0, 1, 2, 3, 4, 8, 19} {
		r := bytes.Clone(response)
		if bad >= 0 {
			r[bad] ^= 1
		}
		raw := &recordingConn{input: bytes.NewReader(r)}
		c := &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectSTUNProbe}
		if _, err := c.Write(request[:10]); err != nil || raw.sent.Len() != 0 {
			t.Fatal("partial STUN request escaped")
		}
		if _, err := c.Write(request[10:]); err != nil || !bytes.Equal(raw.sent.Bytes(), request) {
			t.Fatal("binding not sent")
		}
		got, _ := io.ReadAll(c)
		if bad == -1 && !bytes.Equal(got, response) || bad != -1 && len(got) != 0 {
			t.Errorf("STUN field %d", bad)
		}
	}
	for _, bad := range []int{0, 1, 3, 4, 7} {
		r := bytes.Clone(request)
		r[bad] ^= 1
		raw := &recordingConn{}
		c := &wire{Conn: raw, network: &network{}, purpose: platform.TCPConnectSTUNProbe}
		if _, err := c.Write(r); err == nil || raw.sent.Len() != 0 {
			t.Errorf("unrecognized STUN request field %d", bad)
		}
	}
}

type attempts struct {
	platform.SocketFactory
	count int
}

func (a *attempts) ConnectTCP(_ context.Context, o platform.TCPConnectOptions) (net.Conn, error) {
	a.count++
	return &recordingConn{remote: o.RemoteAddr}, nil
}

func TestPhysicalSocketScope(t *testing.T) {
	g := newGrant()
	g.STUN = "8.8.8.8:3478,8.8.4.4:3478"
	e, err := validate(g)
	if err != nil {
		t.Fatal(err)
	}
	raw := &attempts{}
	nw := &network{endpoints: e, sockets: raw}
	for _, purpose := range []platform.TCPConnectPurpose{platform.TCPConnectManual, platform.TCPConnectDirect, platform.TCPConnectHolePunch, platform.TCPConnectSTUNProbe, platform.TCPConnectFake, platform.TCPConnectProxyNAT, platform.TCPConnectSocks5, platform.TCPConnectPortForward, platform.TCPConnectDataPlane, 255} {
		for _, addr := range []string{"9.9.9.9:11010", "9.9.9.9:11011", "8.8.8.8:3478", "8.8.4.4:3478", "8.8.8.8:5000", "1.1.1.1:5000", "1.1.1.1:443", "127.0.0.1:5000", "169.254.169.254:5000", "10.1.1.1:5000", "[::1]:5000"} {
			o := platform.TCPConnectOptions{Purpose: purpose, RemoteAddr: net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr))}
			if purpose == platform.TCPConnectHolePunch {
				o.Bind.LocalAddr = &net.TCPAddr{IP: net.IPv4zero, Port: 5005}
			}
			want := purpose == platform.TCPConnectManual && addr == "9.9.9.9:11010" ||
				purpose == platform.TCPConnectSTUNProbe && (addr == "8.8.8.8:3478" || addr == "8.8.4.4:3478") ||
				(purpose == platform.TCPConnectDirect || purpose == platform.TCPConnectHolePunch) && addr == "1.1.1.1:5000"
			was := raw.count
			c, err := nw.ConnectTCP(t.Context(), o)
			if c != nil {
				c.Close()
			}
			if (err == nil) != want || (raw.count != was) != want {
				t.Errorf("TCP purpose=%d addr=%s allowed=%t", purpose, addr, err == nil)
			}
		}
	}
	if _, err := nw.BindUDP(t.Context(), platform.UDPBindOptions{}); err == nil {
		t.Fatal("UDP allowed")
	}
	if _, err := nw.LookupIP(t.Context(), platform.DNSQuery{Host: "example.com"}); err == nil {
		t.Fatal("DNS allowed")
	}
	for _, purpose := range []platform.TCPListenPurpose{platform.TCPListenManual, platform.TCPListenDirect, platform.TCPListenProxyNAT, platform.TCPListenSocks5, platform.TCPListenPortForward} {
		o := platform.TCPListenOptions{Purpose: purpose, Bind: platform.TCPBindOptions{LocalAddr: &net.TCPAddr{IP: net.IPv4zero, Port: 3000}}}
		if _, err := nw.ListenTCP(t.Context(), o); err == nil {
			t.Fatal("unexpected TCP listener")
		}
	}
}
