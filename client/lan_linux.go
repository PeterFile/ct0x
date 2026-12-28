package main

import (
	"errors"
	"net"
	"net/netip"
	"syscall"

	"github.com/ebitengine/purego"
)

type ifaddrs struct {
	next  *ifaddrs
	name  *byte
	flags uint32
	addr  *syscall.RawSockaddrInet4
	mask  *syscall.RawSockaddrInet4
}

func nativePrefixes() ([]netip.Prefix, error) {
	unavailable := errors.New("无法读取本机网络接口")
	get, err := purego.Dlsym(purego.RTLD_DEFAULT, "getifaddrs")
	if err != nil {
		return nil, unavailable
	}
	free, err := purego.Dlsym(purego.RTLD_DEFAULT, "freeifaddrs")
	if err != nil {
		return nil, unavailable
	}
	var getifaddrs func(**ifaddrs) int32
	var freeifaddrs func(*ifaddrs)
	purego.RegisterFunc(&getifaddrs, get)
	purego.RegisterFunc(&freeifaddrs, free)
	var head *ifaddrs
	if getifaddrs(&head) != 0 {
		return nil, unavailable
	}
	defer freeifaddrs(head)
	return prefixes(head), nil
}

func prefixes(list *ifaddrs) []netip.Prefix {
	var out []netip.Prefix
	for a := list; a != nil; a = a.next {
		if a.flags&syscall.IFF_UP == 0 || a.flags&syscall.IFF_BROADCAST == 0 || a.flags&(syscall.IFF_LOOPBACK|syscall.IFF_POINTOPOINT) != 0 {
			continue
		}
		if a.addr == nil || a.addr.Family != syscall.AF_INET || a.mask == nil || a.mask.Family != syscall.AF_INET {
			continue
		}
		ones, bits := net.IPMask(a.mask.Addr[:]).Size()
		if bits == 32 {
			out = append(out, netip.PrefixFrom(netip.AddrFrom4(a.addr.Addr), ones))
		}
	}
	return out
}
