package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type relayCounter struct {
	frames, bytes, control, invalid atomic.Int64
}

type observedRelay struct {
	net.Listener
	in, out relayCounter
}

func (l *observedRelay) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &relayConn{Conn: c, relay: l}, nil
}

type relayConn struct {
	net.Conn
	relay   *observedRelay
	in, out []byte
}

func (c *relayConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.in = c.relay.in.observe(append(c.in, p[:n]...))
	return n, err
}

func (c *relayConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.out = c.relay.out.observe(append(c.out, p[:n]...))
	return n, err
}

func (m *relayCounter) observe(data []byte) []byte {
	for len(data) >= 4 {
		size := int(binary.LittleEndian.Uint32(data)) + 4
		if size < 20 || size > 4100 {
			m.invalid.Add(1)
			return nil
		}
		if size > len(data) {
			break
		}
		switch data[12] {
		case 1:
			if data[13] != 1 || data[14] != 1 {
				m.invalid.Add(1)
			}
			m.frames.Add(1)
			m.bytes.Add(int64(size))
		case 2, 4, 5, 8, 9, 13, 14, 15, 20, 21:
			m.control.Add(1)
		default:
			m.invalid.Add(1)
		}
		data = data[size:]
	}
	return data
}

func TestWASMRelay(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := &observedRelay{Listener: listener}
	bootstrap := serveBootstrap(t, relay)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	g := newGrant()
	g.Relay = true
	host, device, hostnet, clientnet := openPairWithGrant(t, ctx, bootstrap, g, false)
	ln, err := host.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for device.Path(ctx) != "relay" {
		select {
		case <-ctx.Done():
			t.Fatal("no relay route")
		case <-time.After(200 * time.Millisecond):
		}
	}
	if device.Direct(ctx) || host.Path(ctx) != "" {
		t.Fatal("incorrect route role")
	}
	payload := bytes.Repeat([]byte("relay"), 4096)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			io.CopyN(c, c, int64(len(payload)))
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
	if _, err = c.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatal("missing relay echo", err)
	}
	for direction, counter := range map[string]*relayCounter{"in": &relay.in, "out": &relay.out} {
		t.Logf("evidence relay %s data=%d bytes=%d control=%d invalid=%d", direction, counter.frames.Load(), counter.bytes.Load(), counter.control.Load(), counter.invalid.Load())
		if counter.invalid.Load() != 0 || counter.control.Load() == 0 || counter.frames.Load() == 0 || counter.bytes.Load() < int64(2*len(payload)) {
			t.Fatal("unexpected relay traffic")
		}
	}
	if hostnet.probes.Load()+clientnet.probes.Load()+clientnet.direct.Load() != 0 {
		t.Fatal("unexpected STUN or direct connection")
	}
	if err := device.Close(); err != nil || device.Path(ctx) != "" {
		t.Fatal("relay remained after close")
	}
}
