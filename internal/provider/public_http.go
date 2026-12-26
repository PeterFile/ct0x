package provider

import (
	"context"
	"net"
	"net/http"
)

func PublicHTTPTransport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, destination string) (net.Conn, error) {
			return publicEgressConnect(ctx, destination)
		},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
	}
}
