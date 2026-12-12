package provider

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type httpModelEndpoint struct {
	*url.URL
	address string
}

func parseHTTPModelEndpoint(raw string) (*httpModelEndpoint, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.RawPath != "" ||
		u.EscapedPath() != u.Path || strings.ContainsAny(raw, "#\\") || strings.HasSuffix(u.Host, ":") {
		return nil, domain.Invalid
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (u.Path == "/" || path.Clean(u.Path) != u.Path) {
		return nil, domain.Invalid
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || (!ip.IsLoopback() && !ip.IsGlobalUnicast()) || (ip.Is4() && ip.As4()[0] == 0) {
		return nil, domain.Invalid
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
		return nil, domain.Invalid
	}
	u.Host = strings.TrimSuffix(u.Host, ":80")
	return &httpModelEndpoint{URL: u, address: net.JoinHostPort(ip.String(), port)}, nil
}

func (endpoint *httpModelEndpoint) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", endpoint.address)
}

func (endpoint *httpModelEndpoint) post(ctx context.Context, transport *http.Transport, body []byte, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String()+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for _, name := range []string{"Authorization", "Accept", "X-Api-Key"} {
		if value := headers.Get(name); value != "" {
			req.Header.Set(name, value)
		}
	}
	return transport.RoundTrip(req)
}

func matchesModelID(data []byte, expected string) bool {
	var id string
	return decodeExactJSONObject(data, map[string]any{"model": &id}, true) == nil && id == expected
}
