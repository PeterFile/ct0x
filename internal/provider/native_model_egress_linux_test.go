package provider

import (
	"bufio"
	"context"
	"crypto/tls"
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

func TestNativeModelEgressRejectsUnknownAuthorities(t *testing.T) {
	var attempted atomic.Int32
	egress, err := newScopedNativeModelEgressWithDial(t.Context(), nativeModelTestDir(t), nativeChatGPTOnly,
		func(context.Context, string, string) (net.Conn, error) {
			attempted.Add(1)
			return nil, fmt.Errorf("unexpected route")
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = egress.Close() })
	for _, request := range []string{
		"CONNECT auth.openai.com:443 HTTP/1.1\r\nHost: auth.openai.com:443\r\n\r\n",
		"CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n",
		"CONNECT chatgpt.com:444 HTTP/1.1\r\nHost: chatgpt.com:444\r\n\r\n",
		"CONNECT us.chatgpt.com:443 HTTP/1.1\r\nHost: us.chatgpt.com:443\r\n\r\n",
		"CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\n\r\n",
		"GET / HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n",
		"CONNECT chatgpt.com:443 HTTP/1.0\r\nHost: chatgpt.com:443\r\n\r\n",
		"CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\nContent-Length: 1\r\n\r\nx",
		"CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
	} {
		peer := openNativeModelEgress(t, egress)
		if _, err := io.WriteString(peer, request); err != nil {
			_ = peer.Close()
			t.Fatal(err)
		}
		reply, err := http.ReadResponse(bufio.NewReader(peer), &http.Request{Method: http.MethodConnect})
		_ = peer.Close()
		if err != nil {
			t.Fatal(err)
		}
		_ = reply.Body.Close()
		if reply.StatusCode != http.StatusForbidden {
			t.Fatalf("request %q returned %s", request, reply.Status)
		}
	}
	if attempted.Load() != 0 {
		t.Fatalf("dialed %d disallowed targets", attempted.Load())
	}
}

func TestNativeModelEgressTunnelsTLSAndClosesActiveConnection(t *testing.T) {
	expectedAuthority := "api.openai.com:443"
	authority := make(chan string, 1)
	upstreamClosed := make(chan struct{})
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer synthetic-test" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "synthetic model returned over TLS\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamClosed)
	}))
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	parent, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	egress, err := newScopedNativeModelEgressWithDial(parent, nativeModelTestDir(t), nativeChatGPTAndAPI, func(ctx context.Context, network, address string) (net.Conn, error) {
		authority <- address
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = egress.Close() })
	info, err := os.Lstat(egress.SocketPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("proxy socket permissions: %v %v", info, err)
	}
	peer := openNativeModelEgress(t, egress)
	if _, err := fmt.Fprintf(peer, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", expectedAuthority, expectedAuthority); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(peer)
	result, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil || result.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v %v", result, err)
	}
	if received := <-authority; received != expectedAuthority {
		t.Fatalf("unexpected mapped authority %q", received)
	}
	config := upstream.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	config.ServerName = "127.0.0.1"
	tunnel := tls.Client(peer, config)
	if err := tunnel.Handshake(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, upstream.URL+"/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer synthetic-test")
	if err := req.Write(tunnel); err != nil {
		t.Fatal(err)
	}
	reply, err := http.ReadResponse(bufio.NewReader(tunnel), req)
	if err != nil || reply.StatusCode != http.StatusOK {
		t.Fatalf("model response: %v %v", reply, err)
	}
	line, err := bufio.NewReader(reply.Body).ReadString('\n')
	if err != nil || line != "synthetic model returned over TLS\n" {
		t.Fatalf("model payload %q: %v", line, err)
	}
	cancel()
	if err := egress.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-upstreamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream TLS stream remained open")
	}
	if _, err = os.Lstat(egress.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("proxy socket persisted: %v", err)
	}
}

func TestNativeModelEgressRejectsNonPublicResolution(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1:443", "10.1.2.3:443", "100.64.0.1:443", "[::1]:443", "[::ffff:127.0.0.1]:443",
		"[fd00::1]:443", "169.254.169.254:443", "0.0.0.0:443", "224.0.0.1:443", "1.1.1.1:444", "chatgpt.com:443",
	} {
		if nativeModelPublicAddress(address) {
			t.Fatalf("public resolution unexpectedly accepted %q", address)
		}
	}
	for _, address := range []string{"1.1.1.1:443", "[2001:4860:4860::8888]:443"} {
		if !nativeModelPublicAddress(address) {
			t.Fatalf("public resolution unexpectedly rejected %q", address)
		}
	}
}

func TestNativeModelEgressRejectsNonPrivateDirectoryAndClosesBeforeServing(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if egress, err := newScopedNativeModelEgress(t.Context(), directory, nativeChatGPTAndAPI); err == nil {
		_ = egress.Close()
		t.Fatal("opened on shared directory")
	}
	egress, err := newScopedNativeModelEgress(t.Context(), nativeModelTestDir(t), nativeChatGPTAndAPI)
	if err != nil {
		t.Fatal(err)
	}
	if err := egress.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(egress.SocketPath); !os.IsNotExist(err) {
		t.Fatalf("proxy socket persisted: %v", err)
	}
}

func nativeModelTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "awm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func openNativeModelEgress(t *testing.T, egress *nativeModelEgress) net.Conn {
	t.Helper()
	peer, err := net.DialTimeout("unix", egress.SocketPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return peer
}
