package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"

	"github.com/easytier/easytier/easytier-go/platform"
)

const frameTimeout = 10 * time.Second

type wire struct {
	net.Conn
	network *network
	purpose platform.TCPConnectPurpose

	readMu, writeMu sync.Mutex
	ready, pending  []byte
	expiry          *time.Timer

	closed      bool
	local, peer uint32
	transaction []byte
	responded   bool
}

func (c *wire) Close() error {
	c.network.mu.Lock()
	c.closed = true
	delete(c.network.live, c)
	if c.network.manual == c {
		c.network.manual = nil
	}
	c.network.mu.Unlock()
	return c.Conn.Close()
}

func (c *wire) size(header []byte, outgoing bool) (int, error) {
	if c.purpose == platform.TCPConnectSTUNProbe {
		n := int(binary.BigEndian.Uint16(header[2:])) + 20
		if n > 4096 || n%4 != 0 || outgoing && n != 20 {
			return 0, errDenied
		}
		return n, nil
	}
	n := binary.LittleEndian.Uint32(header)
	if n < 16 || n > 4096 {
		return 0, errDenied
	}
	return int(n) + 4, nil
}

func (c *wire) allow(frame []byte, outgoing bool) (bool, error) {
	if c.purpose == platform.TCPConnectManual && frame[12] == 1 {
		return c.allowRelay(frame, outgoing), nil
	}
	c.network.mu.Lock()
	defer c.network.mu.Unlock()
	if c.closed {
		return false, net.ErrClosed
	}
	if c.purpose == platform.TCPConnectSTUNProbe {
		kind := binary.BigEndian.Uint16(frame)
		if outgoing && kind == 1 && c.transaction == nil && binary.BigEndian.Uint32(frame[4:]) == 0x2112a442 {
			c.transaction = bytes.Clone(frame[4:20])
			return true, nil
		}
		if !outgoing && kind == 0x101 && !c.responded && bytes.Equal(c.transaction, frame[4:20]) {
			c.responded = true
			return true, nil
		}
		return false, errDenied
	}
	from, to := binary.LittleEndian.Uint32(frame[4:]), binary.LittleEndian.Uint32(frame[8:])
	source, dest := &c.local, &c.peer
	if !outgoing {
		source, dest = dest, source
	}
	switch frame[12] {
	case 2:
		if c.purpose != platform.TCPConnectManual || c.network.relay != nil {
			if from == 0 || to != 0 || *source != 0 || from == *dest {
				return false, errDenied
			}
			*source = from
			if *dest != 0 {
				c.network.live[c] = struct{}{}
			}
		}
		return true, nil
	case 4, 5, 8, 9, 13, 14, 15, 20, 21:
		return true, nil
	case 1:
		_, live := c.network.live[c]
		return live && from == *source && to == *dest && frame[14] == 1 && frame[13]&0x05 == 1, nil
	case 10, 11, 12, 16, 17, 18, 19:
		return false, nil
	default:
		return false, errDenied
	}
}

func (c *wire) allowRelay(frame []byte, outgoing bool) bool {
	if c.network.relay == nil || frame[13] != 1 || frame[14] != 1 {
		return false
	}
	local, peer := binary.LittleEndian.Uint32(frame[4:]), binary.LittleEndian.Uint32(frame[8:])
	if !outgoing {
		local, peer = peer, local
	}
	c.network.mu.Lock()
	active := !c.closed && c.network.manual == c && c.local == local && c.peer != 0 && peer != c.peer
	c.network.mu.Unlock()
	if !active || local == 0 || peer == 0 || local == peer {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), frameTimeout)
	defer cancel()
	return c.network.relay(ctx, peer) == (path{peer, c})
}

func (c *wire) readFrame() ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(c.Conn, header[:1]); err != nil {
		return nil, err
	}
	if err := c.Conn.SetReadDeadline(time.Now().Add(frameTimeout)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(c.Conn, header[1:]); err != nil {
		return nil, err
	}
	size, err := c.size(header[:], false)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, size)
	copy(frame, header[:])
	if _, err := io.ReadFull(c.Conn, frame[4:]); err != nil {
		return nil, err
	}
	return frame, c.Conn.SetReadDeadline(time.Time{})
}

func (c *wire) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for len(c.ready) == 0 && len(p) != 0 {
		frame, err := c.readFrame()
		if err != nil {
			c.Close()
			return 0, err
		}
		ok, err := c.allow(frame, false)
		if err != nil {
			c.Close()
			return 0, err
		}
		if ok {
			c.ready = frame
		}
	}
	n := copy(p, c.ready)
	c.ready = c.ready[n:]
	return n, nil
}

func (c *wire) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if len(p) > 1<<20 {
		c.Close()
		return 0, errDenied
	}
	data := p
	if len(c.pending) != 0 {
		data = append(c.pending, p...)
		c.pending = nil
	}
	for len(data) >= 4 {
		size, err := c.size(data[:4], true)
		if err != nil {
			c.Close()
			return 0, err
		}
		if len(data) < size {
			break
		}
		if c.expiry != nil {
			c.expiry.Stop()
			c.expiry = nil
		}
		ok, err := c.allow(data[:size], true)
		if err != nil {
			c.Close()
			return 0, err
		}
		if ok {
			if err := c.Conn.SetWriteDeadline(time.Now().Add(frameTimeout)); err != nil {
				c.Close()
				return 0, err
			}
			n, err := c.Conn.Write(data[:size])
			if err == nil && n != size {
				err = io.ErrShortWrite
			}
			if err != nil {
				c.Close()
				return 0, err
			}
		}
		data = data[size:]
	}
	if len(data) != 0 {
		c.pending = bytes.Clone(data)
		if c.expiry == nil {
			c.expiry = time.AfterFunc(frameTimeout, func() { c.Close() })
		}
	}
	return len(p), nil
}
