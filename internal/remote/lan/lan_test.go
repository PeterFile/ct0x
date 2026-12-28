package lan

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"
)

func TestLANInterfaceTracksMask(t *testing.T) {
	wide, ok := localLink("wlan", netip.MustParsePrefix("192.168.1.2/24"))
	narrow, valid := localLink("wlan", netip.MustParsePrefix("192.168.1.2/25"))
	peer := netip.MustParseAddr("192.168.1.222")
	if !ok || !valid || !wide.contains(peer) || narrow.contains(peer) {
		t.Fatal("掩码变化没有改变可用地址范围")
	}
	if wide.Interface == narrow.Interface {
		t.Fatal("同名同地址更换掩码后仍沿用旧接口")
	}
}

func TestLANInterfaces(t *testing.T) {
	for _, raw := range []string{"127.0.0.1/8", "0.0.0.0/0", "::1/128", "::ffff:10.1.2.3/120", "169.254.23.1/16", "198.51.100.2/24", "10.0.0.0/24", "10.0.0.255/24", "10.1.2.3/7", "172.16.2.3/11", "192.168.2.3/15", "10.1.2.3/32"} {
		if _, ok := localLink("wlan", netip.MustParsePrefix(raw)); ok {
			t.Errorf("接受不适用的网络 %s", raw)
		}
	}
	l, ok := localLink("wlan", netip.MustParsePrefix("192.168.4.16/23"))
	if !ok || l.broadcast.String() != "192.168.5.255" || !l.contains(netip.MustParseAddr("192.168.5.22")) {
		t.Fatal("不接受同一网段的设备")
	}
	for _, ip := range []string{"192.168.6.1", "192.168.4.0", "192.168.5.255", "127.0.0.1", "::ffff:192.168.4.19"} {
		if l.contains(netip.MustParseAddr(ip)) {
			t.Errorf("接受越界地址 %s", ip)
		}
	}
	for _, addr := range []string{"127.0.0.1:7310", "localhost:7310", "[::1]:7310", "[::ffff:10.1.2.3]:1", "192.168.4.1:0", "198.51.100.2:80", "192.168.4.4:443/path"} {
		if Valid(addr) {
			t.Errorf("接受非法目标 %s", addr)
		}
	}
	invalid := Interface{Name: "missing", Address: "127.0.0.1"}
	if ln, err := Listen(invalid); err == nil {
		ln.Close()
		t.Fatal("失效接口上开放了监听")
	}
	if a, err := Advertise(invalid, "127.0.0.1:0", nil); err == nil {
		a.Close()
		t.Fatal("失效接口上启动了发现")
	}
}

func localUDP(t *testing.T) (*net.UDPConn, netip.AddrPort) {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, c.LocalAddr().(*net.UDPAddr).AddrPort()
}

func loopback() []link {
	return []link{{Interface: Interface{Prefix: netip.MustParsePrefix("127.0.0.1/8")}, broadcast: netip.MustParseAddr("127.255.255.255")}}
}

func TestLANDiscoveryTrustsOnlyPacketSourceOnSelectedLink(t *testing.T) {
	root := []byte("host")
	dst, target := localUDP(t)
	src, source := localUDP(t)
	other, alternate := localUDP(t)
	nonce := make([]byte, 16)
	good := offer(sha256.Sum256(root), source, nonce)
	for _, packet := range [][]byte{
		good,
		offer(sha256.Sum256(root), netip.AddrPortFrom(netip.MustParseAddr("10.1.2.3"), alternate.Port()), nonce),
		offer(sha256.Sum256([]byte("other")), alternate, nonce),
		append(offer(sha256.Sum256(root), alternate, nonce), 1),
		good[:1],
	} {
		if _, err := other.WriteToUDPAddrPort(packet, target); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := src.WriteToUDPAddrPort(good, target); err != nil {
			t.Fatal(err)
		}
	}
	got, err := receive(t.Context(), dst, loopback(), root)
	if err != nil || !slices.Equal(got, []string{source.String()}) {
		t.Fatalf("重复或伪造的发现消息被接受：%v %v", got, err)
	}
	if _, err := src.WriteToUDPAddrPort(good, target); err != nil {
		t.Fatal(err)
	}
	l, _ := localLink("other", netip.MustParsePrefix("10.1.2.3/24"))
	got, err = receive(t.Context(), dst, []link{l}, root)
	if err != nil || len(got) != 0 {
		t.Fatalf("接受来自其他网段的发现消息：%v %v", got, err)
	}
}

func TestLANAnnouncementAddressChangeAndShutdown(t *testing.T) {
	root := []byte("host")
	dst, target := localUDP(t)
	old, first := localUDP(t)
	next, second := localUDP(t)
	for _, pair := range []struct {
		conn *net.UDPConn
		addr netip.AddrPort
	}{{old, first}, {next, second}} {
		a := announce(pair.conn, target, pair.addr, root, func() bool { return true })
		got, err := receive(t.Context(), dst, loopback(), root)
		if closeErr := a.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || !slices.Equal(got, []string{pair.addr.String()}) {
			t.Fatalf("未找到当前主机：%v %v", got, err)
		}
		reused, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(pair.addr))
		if err != nil {
			t.Fatal("关闭后仍占用端口", err)
		}
		reused.Close()
	}
	if err := dst.SetReadDeadline(time.Now().Add(interval + 250*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dst.ReadFromUDP(make([]byte, 128)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("关闭后无法确认公告已停止", err)
	}
}

func TestLANDiscoveryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Discover(ctx, []byte("host")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	dst, _ := localUDP(t)
	if _, err := receive(ctx, dst, loopback(), []byte("host")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLANListenerOnlyAcceptsSelectedSubnet(t *testing.T) {
	outside, _ := localLink("other", netip.MustParsePrefix("10.1.2.3/24"))
	for _, tc := range []struct {
		name       string
		subnet     link
		active, ok bool
	}{
		{"same", loopback()[0], true, true},
		{"unrelated", outside, true, false},
		{"stale", loopback()[0], false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ln := &listener{base, tc.subnet, func() bool { return tc.active }}
			defer ln.Close()
			done := make(chan error, 1)
			go func() {
				conn, err := ln.Accept()
				if err == nil {
					_, err = conn.Write([]byte("x"))
					conn.Close()
				}
				done <- err
			}()
			c, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			n, err := c.Read(b[:])
			if tc.ok {
				if err != nil || n != 1 || b[0] != 'x' {
					t.Fatal("同网段连接未通过", err)
				}
			} else if n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("越界连接未立即关闭", err)
			}
			ln.Close()
			if err := <-done; tc.ok && err != nil || !tc.ok && !errors.Is(err, net.ErrClosed) {
				t.Fatal("监听状态异常", err)
			}
		})
	}
}

func TestLANNativePrefixes(t *testing.T) {
	subnet := netip.MustParsePrefix("192.168.4.17/23")
	var readErr error
	source := PrefixSource(func() ([]netip.Prefix, error) {
		return []netip.Prefix{subnet, netip.MustParsePrefix("198.51.100.4/24"), netip.MustParsePrefix("10.0.0.1/7")}, readErr
	})
	if !source.Valid("192.168.5.18:4444") {
		t.Fatal("系统返回的同网段候选不可用")
	}
	for _, addr := range []string{"10.0.0.2:1111", "198.51.100.8:5555", "192.168.6.5:1", "192.168.4.0:2", "192.168.5.255:2"} {
		if source.Valid(addr) {
			t.Fatal("系统提供的网段绕过局域网限制")
		}
	}
	subnet = netip.MustParsePrefix("192.168.4.17/25")
	if source.Valid("192.168.5.18:4444") || !source.Valid("192.168.4.18:4444") {
		t.Fatal("没有使用当前子网掩码")
	}
	readErr = errors.New("网络接口不可用")
	if source.Valid("192.168.4.18:4444") {
		t.Fatal("读取网卡失败后沿用旧地址")
	}
	if _, err := source.Discover(t.Context(), []byte("host")); !errors.Is(err, readErr) {
		t.Fatal("发现未检查当前网卡", err)
	}
}
