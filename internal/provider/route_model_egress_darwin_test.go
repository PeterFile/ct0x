package provider

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestMessageRouteProxyRejectsNonModelDestinationsBeforeDial(t *testing.T) {
	var calls atomic.Int64
	proxy, config := darwinRouteProxyFixture(t, func(context.Context, string, string) (net.Conn, error) {
		calls.Add(1)
		return nil, errors.New("offline fixture")
	})
	status := func(request string) int {
		t.Helper()
		peer := openDarwinRouteProxy(t, proxy, config)
		defer peer.Close()
		if _, err := io.WriteString(peer, request); err != nil {
			t.Fatal(err)
		}
		reply, err := http.ReadResponse(bufio.NewReader(peer), &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Fatal(err)
		}
		defer reply.Body.Close()
		return reply.StatusCode
	}
	for _, request := range []string{
		"CONNECT auth.openai.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n",
		"CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n",
		"CONNECT chatgpt.com:80 HTTP/1.1\r\nHost: chatgpt.com:80\r\n\r\n",
		"CONNECT 127.0.0.1:1 HTTP/1.1\r\nHost: 127.0.0.1:1\r\n\r\n",
		"CONNECT https://chatgpt.com:443/path HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n",
		"CONNECT chatgpt.com:443 HTTP/1.0\r\nHost: chatgpt.com:443\r\n\r\n",
		"CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\nContent-Length: 1\r\n\r\nx",
		"GET / HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n",
	} {
		if got := status(request); got != http.StatusForbidden {
			t.Errorf("synthetic denied request %q returned %d", request, got)
		}
	}
	conflict := httptest.NewRequest(http.MethodConnect, "chatgpt.com:443", nil)
	conflict.Host = "auth.openai.com:443"
	if nativeModelDestinationForScope(conflict, nativeChatGPTOnly) != "" || calls.Load() != 0 || !proxy.oauthBlock.Load() {
		t.Fatal("unsanctioned model authority was not blocked before dial")
	}
	if got := status("CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n"); got != http.StatusBadGateway || calls.Load() != 1 {
		t.Fatalf("exact model CONNECT did not reach the sole scoped dial, status=%d calls=%d", got, calls.Load())
	}
}

func TestMessageRouteProxyDrainsReverseDirectionAfterUpstreamFIN(t *testing.T) {
	upstream, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	const first = "synthetic upstream payload"
	const reverse = "synthetic client payload after FIN"
	received := make(chan error, 1)
	go func() {
		conn, err := upstream.AcceptTCP()
		if err != nil {
			received <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.WriteString(conn, first); err != nil {
			received <- err
			return
		}
		if err := conn.CloseWrite(); err != nil {
			received <- err
			return
		}
		body, err := io.ReadAll(conn)
		if err == nil && string(body) != reverse {
			err = fmt.Errorf("reverse relay delivered %d bytes, want %d", len(body), len(reverse))
		}
		received <- err
	}()

	proxy, config := darwinRouteProxyFixture(t, func(ctx context.Context, network, destination string) (net.Conn, error) {
		if network != "tcp" || destination != "chatgpt.com:443" {
			return nil, errors.New("unexpected synthetic model authority")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", upstream.Addr().String())
	})
	peer := openDarwinRouteProxy(t, proxy, config)
	defer peer.Close()
	if _, err := io.WriteString(peer, "CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(peer)
	header, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil || header.StatusCode != http.StatusOK {
		t.Fatalf("synthetic TLS CONNECT failed: %v", err)
	}
	body, err := io.ReadAll(reader)
	if err != nil || string(body) != first {
		t.Fatalf("CONNECT client did not receive upstream payload and EOF: %v", err)
	}
	_, writeErr := io.WriteString(peer, reverse)
	_ = peer.CloseWrite()
	if err := <-received; err != nil || writeErr != nil {
		t.Fatalf("relay did not drain remaining direction: upstream=%v writing=%v", err, writeErr)
	}
}

func darwinRouteProxyFixture(t *testing.T, dial nativeModelDial) (*nativeModelEgress, *tls.Config) {
	t.Helper()
	caPath := filepath.Join(t.TempDir(), "proxy-ca.pem")
	proxy, err := startDarwinModelEgress(t.Context(), caPath, nil, nativeChatGPTOnly, dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := proxy.Close(); err != nil {
			t.Error(err)
		}
	})
	info, err := os.Stat(caPath)
	if err != nil || info.Mode().Perm() != 0400 {
		t.Fatalf("proxy root permissions: %v %v", info, err)
	}
	ca, err := os.ReadFile(caPath)
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		t.Fatalf("private proxy root is unavailable: %v", err)
	}
	return proxy, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

func openDarwinRouteProxy(t *testing.T, proxy *nativeModelEgress, config *tls.Config) *tls.Conn {
	t.Helper()
	network := &net.Dialer{Timeout: 3 * time.Second}
	peer, err := tls.DialWithDialer(network, "tcp4", proxy.listener.Addr().String(), config)
	if err != nil {
		t.Fatal(err)
	}
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	return peer
}
