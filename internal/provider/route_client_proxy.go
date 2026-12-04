package provider

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

const routeModelAuthority = "chatgpt.com:443"

type routeAddressProxy struct {
	address string
	close   func()
}

func startMessageRouteProxy(ctx context.Context) (routeAddressProxy, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return routeAddressProxy{}, err
	}
	ctx, stop := context.WithCancel(ctx)
	dial := (&net.Dialer{Timeout: 2 * time.Second}).DialContext
	server := &http.Server{
		Handler:           routeProxyHandler(ctx, dial),
		ReadHeaderTimeout: time.Second,
		MaxHeaderBytes:    4096,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	return routeAddressProxy{
		address: listener.Addr().String(),
		close: func() {
			stop()
			_ = listener.Close()
			_ = server.Close()
			<-done
		},
	}, nil
}

func routeProxyHandler(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != routeModelAuthority || r.RequestURI != routeModelAuthority ||
			r.URL.Host != routeModelAuthority || r.URL.Scheme != "" || r.URL.User != nil || r.URL.Path != "" ||
			r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			http.Error(w, "destination denied", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "connection limit", http.StatusServiceUnavailable)
			return
		}
		upstream, err := dial(ctx, "tcp", routeModelAuthority)
		if err != nil {
			http.Error(w, "model service unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "proxy unavailable", http.StatusServiceUnavailable)
			return
		}
		client, buf, err := hijacker.Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		cancel := context.AfterFunc(ctx, func() {
			_ = client.Close()
			_ = upstream.Close()
		})
		defer cancel()
		if until, ok := ctx.Deadline(); ok {
			_ = client.SetDeadline(until)
			_ = upstream.SetDeadline(until)
		}
		if _, err := buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buf.Flush() != nil {
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(upstream, buf.Reader)
			if tcp, ok := upstream.(*net.TCPConn); ok {
				_ = tcp.CloseWrite()
			}
		}()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
		_ = upstream.Close()
		<-done
	})
}
