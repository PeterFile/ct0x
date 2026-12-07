//go:build linux || darwin

package provider

import (
	"net"
	"net/netip"
	"strings"
)

func publicEgressEnv(proxy, caPath string) []string {
	return []string{
		"HTTPS_PROXY=" + proxy,
		"HTTP_PROXY=" + proxy,
		"https_proxy=" + proxy,
		"http_proxy=" + proxy,
		"AW_PUBLIC_EGRESS_CA=" + caPath,
		"NODE_EXTRA_CA_CERTS=" + caPath,
		"GIT_PROXY_SSL_CAINFO=" + caPath,
	}
}

func publicEgressDNSName(host string) (string, bool) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	labels := strings.Split(host, ".")
	if len(labels) < 2 || len(host) > 253 {
		return "", false
	}
	for _, suffix := range []string{".localhost", ".local", ".home.arpa", ".internal", ".in-addr.arpa", ".ip6.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return "", false
		}
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, c := range label {
			if c != '-' && !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') {
				return "", false
			}
		}
	}
	tld := labels[len(labels)-1]
	if tld[0] < 'a' || tld[0] > 'z' {
		return "", false
	}
	return host + ".", true
}

var publicEgressIPv6 = netip.MustParsePrefix("2000::/3")

var nonPublicIPRanges = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicEgressAddress(address netip.Addr) bool {
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.Is4In6() || address.Zone() != "" ||
		(address.Is6() && !publicEgressIPv6.Contains(address)) {
		return false
	}
	for _, prefix := range nonPublicIPRanges {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func hostInterfaceContains(address netip.Addr) (bool, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return true, err
	}
	for _, local := range addresses {
		prefix, err := netip.ParsePrefix(local.String())
		if err != nil {
			return true, err
		}
		if prefix.Contains(address) {
			return true, nil
		}
	}
	return false, nil
}
