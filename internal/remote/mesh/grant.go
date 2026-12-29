package mesh

import (
	"errors"
	"net/netip"
	"strings"
)

const HostIP = "10.134.56.1"

type Grant struct {
	Direct    string `json:"direct,omitempty"`
	Epoch     string `json:"epoch"`
	Bootstrap string `json:"bootstrap"`
	STUN      string `json:"stun"`
	Relay     bool   `json:"relay,omitempty"`
	Name      string `json:"name"`
	Secret    string `json:"secret"`
	Address   string `json:"address"`
}

type endpoints struct {
	bootstrap netip.AddrPort
	stun      []netip.AddrPort
}

var reserved = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (e endpoints) candidate(ip netip.Addr) bool {
	if !public(ip) || ip == e.bootstrap.Addr() {
		return false
	}
	for _, s := range e.stun {
		if ip == s.Addr() {
			return false
		}
	}
	return true
}

func parseEndpoints(bootstrap, stun string) (endpoints, error) {
	raw, ok := strings.CutPrefix(bootstrap, "tcp://")
	peer, err := netip.ParseAddrPort(raw)
	if !ok || err != nil || !public(peer.Addr()) || peer.Port() == 0 || peer.String() != raw {
		return endpoints{}, errors.New("请填写 tcp://公网IPv4:端口 格式的引导地址")
	}
	e := endpoints{bootstrap: peer}
	if stun != "" {
		for addr := range strings.SplitSeq(stun, ",") {
			s, err := netip.ParseAddrPort(addr)
			if len(e.stun) >= 2 || err != nil || !e.candidate(s.Addr()) || s.Port() == 0 || s.String() != addr {
				return endpoints{}, errors.New("最多填写两个自管 TCP STUN 公网IPv4:端口，用英文逗号分隔，IP 不能与其他地址重复")
			}
			e.stun = append(e.stun, s)
		}
	}
	return e, nil
}

func ValidateEndpoint(bootstrap, stun string) error {
	_, err := parseEndpoints(bootstrap, stun)
	return err
}

var excludedIPv6 = [...]netip.Prefix{
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func PublicAddress(ip netip.Addr) bool {
	if ip.Is4() {
		return public(ip)
	}
	if ip.Zone() != "" || !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, prefix := range excludedIPv6 {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func Validate(g Grant) error {
	_, err := validate(g)
	return err
}

func validate(g Grant) (endpoints, error) {
	for _, s := range []string{g.Epoch, g.Name, g.Secret} {
		if len(s) != 26 || strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			return endpoints{}, errors.New("公网配置无效，请回到局域网重新连接")
		}
	}
	if g.Epoch == g.Name || g.Epoch == g.Secret || g.Name == g.Secret || g.Relay && g.STUN != "" {
		return endpoints{}, errors.New("公网配置无效，请回到局域网重新连接")
	}
	ip, err := netip.ParseAddr(g.Address)
	if err != nil || !netip.MustParsePrefix("10.134.56.0/24").Contains(ip) || ip.As4()[3] == 0 || ip.As4()[3] == 255 {
		return endpoints{}, errors.New("公网虚拟地址无效，请回到局域网重新连接")
	}
	if g.Direct != "" {
		addr, err := netip.ParseAddrPort(g.Direct)
		if g.Bootstrap != "" || g.STUN != "" || g.Relay || err != nil || addr.Port() < 1024 || addr.String() != g.Direct || !PublicAddress(addr.Addr()) {
			return endpoints{}, errors.New("自动直连地址无效，请回到局域网更新设置")
		}
		return endpoints{}, nil
	}
	return parseEndpoints(g.Bootstrap, g.STUN)
}
