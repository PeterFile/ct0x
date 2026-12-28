package lan

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"time"
)

type Interface struct {
	Name    string       `json:"name"`
	Address string       `json:"address"`
	Prefix  netip.Prefix `json:"-"`
}

type link struct {
	Interface
	broadcast netip.Addr
}

func localLink(name string, prefix netip.Prefix) (link, bool) {
	ip := prefix.Addr()
	if !ip.Is4() || !ip.IsPrivate() || prefix.Bits() > 30 || !prefix.Masked().Addr().IsPrivate() {
		return link{}, false
	}
	raw := ip.As4()
	hostMask := uint32(1)<<(32-prefix.Bits()) - 1
	binary.BigEndian.PutUint32(raw[:], binary.BigEndian.Uint32(raw[:])|hostMask)
	l := link{Interface{name, ip.String(), prefix}, netip.AddrFrom4(raw)}
	return l, l.broadcast.IsPrivate() && l.contains(ip)
}

func (l link) contains(ip netip.Addr) bool {
	return l.Prefix.Contains(ip) && ip != l.broadcast && ip != l.Prefix.Masked().Addr()
}

func links() ([]link, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, errors.New("无法读取本机网络接口")
	}
	var result []link
	for _, nic := range interfaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagBroadcast == 0 || nic.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil {
				continue
			}
			if l, ok := localLink(nic.Name, prefix); ok {
				result = append(result, l)
				break
			}
		}
	}
	return result, nil
}

func Interfaces() ([]Interface, error) {
	all, err := links()
	result := make([]Interface, len(all))
	for i, l := range all {
		result[i] = l.Interface
	}
	return result, err
}

func lookup(iface Interface) (link, error) {
	all, err := links()
	if err != nil {
		return link{}, err
	}
	for _, l := range all {
		if l.Interface == iface {
			return l, nil
		}
	}
	return link{}, errors.New("所选局域网地址已不可用，请重新选择网络接口")
}

type PrefixSource func() ([]netip.Prefix, error)

func (s PrefixSource) links() ([]link, error) {
	if s == nil {
		return links()
	}
	prefixes, err := s()
	if err != nil {
		return nil, err
	}
	var all []link
	for _, prefix := range prefixes {
		if l, ok := localLink("", prefix); ok {
			all = append(all, l)
		}
	}
	return all, nil
}

func Valid(address string) bool { return PrefixSource(nil).Valid(address) }

func (s PrefixSource) Valid(address string) bool {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || addr.Port() == 0 || !addr.Addr().Is4() || !addr.Addr().IsPrivate() {
		return false
	}
	all, err := s.links()
	return err == nil && slices.ContainsFunc(all, func(l link) bool { return l.contains(addr.Addr()) })
}

func (l link) current() bool {
	current, err := lookup(l.Interface)
	return err == nil && current == l
}

type listener struct {
	net.Listener
	link    link
	current func() bool
}

func Listen(iface Interface) (net.Listener, error) { return ListenPort(iface, 0) }

func ListenPort(iface Interface, port uint16) (net.Listener, error) {
	l, err := lookup(iface)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", netip.AddrPortFrom(l.Prefix.Addr(), port).String())
	if err != nil {
		return nil, errors.New("无法监听所选局域网地址")
	}
	return &listener{ln, l, l.current}, nil
}

func (ln *listener) Accept() (net.Conn, error) {
	for {
		conn, err := ln.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if ln.link.contains(peer) && ln.current() {
			return conn, nil
		}
		conn.Close()
	}
}

const discoveryPort = 47310
const marker = "ct0x-lan/1"
const interval = time.Second

type announcement struct {
	conn *net.UDPConn
	stop context.CancelFunc
	done chan struct{}
}

func (a *announcement) Close() error {
	a.stop()
	err := a.conn.Close()
	<-a.done
	return err
}

func Advertise(iface Interface, address string, root []byte) (io.Closer, error) {
	l, err := lookup(iface)
	if err != nil {
		return nil, err
	}
	source, err := netip.ParseAddrPort(address)
	if err != nil || source.Addr() != l.Prefix.Addr() || source.Port() == 0 || len(root) == 0 {
		return nil, errors.New("局域网发现地址或主机身份无效")
	}
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(source))
	if err != nil {
		return nil, errors.New("无法启用局域网发现")
	}
	return announce(conn, netip.AddrPortFrom(l.broadcast, discoveryPort), source, root, l.current), nil
}

func announce(conn *net.UDPConn, target, source netip.AddrPort, root []byte, current func() bool) *announcement {
	ctx, stop := context.WithCancel(context.Background())
	a := &announcement{conn, stop, make(chan struct{})}
	id := sha256.Sum256(root)
	go func() {
		defer close(a.done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for {
			if current() {
				var nonce [16]byte
				rand.Read(nonce[:])
				conn.WriteToUDPAddrPort(offer(id, source, nonce[:]), target)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return a
}

func offer(id [32]byte, source netip.AddrPort, nonce []byte) []byte {
	hash := sha256.New()
	hash.Write(id[:])
	hash.Write([]byte(source.String()))
	hash.Write(nonce)
	return hash.Sum(append([]byte(marker), nonce...))
}

func Discover(ctx context.Context, root []byte) ([]string, error) {
	return PrefixSource(nil).Discover(ctx, root)
}

func (s PrefixSource) Discover(ctx context.Context, root []byte) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(root) == 0 {
		return nil, errors.New("未提供已配对的主机身份")
	}
	all, err := s.links()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("没有可用的局域网接口")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: discoveryPort})
	if err != nil {
		return nil, errors.New("无法接收局域网发现消息")
	}
	defer conn.Close()
	return receive(ctx, conn, all, root)
}

func receive(ctx context.Context, conn *net.UDPConn, all []link, root []byte) ([]string, error) {
	if err := conn.SetReadDeadline(time.Now().Add(2*interval + 200*time.Millisecond)); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	id := sha256.Sum256(root)
	var b [len(marker) + 16 + sha256.Size + 1]byte
	var result []string
	for len(result) < 8 {
		n, source, err := conn.ReadFromUDPAddrPort(b[:])
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				break
			}
			return nil, errors.New("无法读取局域网发现消息")
		}
		if n != len(b)-1 || source.Port() == 0 || !slices.ContainsFunc(all, func(l link) bool { return l.contains(source.Addr()) }) {
			continue
		}
		if bytes.Equal(b[:n], offer(id, source, b[len(marker):len(marker)+16])) && !slices.Contains(result, source.String()) {
			if len(result) == 0 {
				conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
			}
			result = append(result, source.String())
		}
	}
	return result, nil
}
