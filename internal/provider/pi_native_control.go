//go:build linux || darwin

package provider

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
)

func piModelEgressDestination(baseURL string) (string, error) {
	uri, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return "", piModelMismatch
	}
	port := uri.Port()
	if port != "" && port != "443" {
		return "", piModelMismatch
	}
	host := strings.ToLower(uri.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "auth.openai.com" || host == "oauth2.googleapis.com" {
		return "", piModelMismatch
	}
	dest := net.JoinHostPort(host, "443")
	if _, err := netip.ParseAddr(host); err == nil && !nativeModelPublicAddress(dest) {
		return "", piModelMismatch
	}
	return dest, nil
}
