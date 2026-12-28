package main

import (
	"net"
	"net/netip"
	"runtime"
	"slices"
	"syscall"
	"testing"
)

func TestNativePrefixes(t *testing.T) {
	good := ifaddrs{
		flags: syscall.IFF_UP | syscall.IFF_BROADCAST,
		addr:  &syscall.RawSockaddrInet4{Family: syscall.AF_INET, Addr: [4]byte{192, 168, 6, 44}},
		mask:  &syscall.RawSockaddrInet4{Family: syscall.AF_INET, Addr: [4]byte{255, 255, 252, 0}},
	}
	for _, bad := range []ifaddrs{
		{},
		{flags: good.flags, addr: good.addr},
		{flags: good.flags, mask: good.mask},
		{flags: good.flags, addr: good.addr, mask: &syscall.RawSockaddrInet4{Family: syscall.AF_INET, Addr: [4]byte{255, 128, 255, 0}}},
		{flags: good.flags, addr: &syscall.RawSockaddrInet4{Family: syscall.AF_INET6}, mask: good.mask},
		{flags: syscall.IFF_BROADCAST, addr: good.addr, mask: good.mask},
		{flags: syscall.IFF_UP, addr: good.addr, mask: good.mask},
		{flags: good.flags | syscall.IFF_LOOPBACK, addr: good.addr, mask: good.mask},
		{flags: good.flags | syscall.IFF_POINTOPOINT, addr: good.addr, mask: good.mask},
	} {
		bad.next = &good
		got := prefixes(&bad)
		if !slices.Equal(got, []netip.Prefix{netip.MustParsePrefix("192.168.6.44/22")}) {
			t.Fatal("不能正确读取有效接口的地址和掩码")
		}
	}
}

func TestSystemPrefixes(t *testing.T) {
	got, err := nativePrefixes()
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range got {
		if !prefix.IsValid() || !prefix.Addr().Is4() || prefix.Addr().IsLoopback() {
			t.Fatal("系统返回了无效的局域网前缀")
		}
	}
	if runtime.GOOS == "android" {
		return
	}
	all, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, nic := range all {
		if nic.Flags&(net.FlagUp|net.FlagBroadcast) != net.FlagUp|net.FlagBroadcast || nic.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err == nil && p.Addr().Is4() && !slices.Contains(got, p) {
				t.Fatal("原生接口缺少系统提供的 IPv4 网段")
			}
		}
	}
}
