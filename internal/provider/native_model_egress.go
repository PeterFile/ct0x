//go:build linux || darwin

package provider

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

const nativeModelEgressMaxHandlers = 16

type nativeModelDial func(context.Context, string, string) (net.Conn, error)

type nativeModelEgressScope uint8

const (
	nativeChatGPTOnly nativeModelEgressScope = iota
	nativeChatGPTAndAPI
)

type nativeModelTunnel struct {
	client   net.Conn
	upstream net.Conn
}

type nativeModelEgress struct {
	SocketPath  string
	ctx         context.Context
	cancel      context.CancelFunc
	server      *http.Server
	listener    net.Listener
	served      chan struct{}
	dial        nativeModelDial
	destination func(*http.Request) string
	modelOnly   bool
	oauthBlock  atomic.Bool
	piLocal     atomic.Pointer[piLocalGateway]
	piAuth      atomic.Value
	browser     http.Handler
	mu          sync.Mutex
	closed      bool
	pending     int
	active      map[*nativeModelTunnel]struct{}
	handlers    sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

func newScopedNativeModelEgress(ctx context.Context, privateDir string, scope nativeModelEgressScope) (*nativeModelEgress, error) {
	return newScopedNativeModelEgressWithDial(ctx, privateDir, scope, nativeModelDialer())
}

func nativeModelDialer() nativeModelDial {
	dialer := net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_ string, address string, _ syscall.RawConn) error {
			if !nativeModelPublicAddress(address) {
				return errors.New("模型地址必须解析到公网")
			}
			return nil
		},
	}
	return dialer.DialContext
}

func nativeModelPublicAddress(address string) bool {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Port() != 443 {
		return false
	}
	ip := endpoint.Addr().Unmap()
	carrierGradeNAT := netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10)
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !carrierGradeNAT.Contains(ip)
}

func newScopedNativeModelEgressWithDial(parent context.Context, privateDir string, scope nativeModelEgressScope, dial nativeModelDial) (*nativeModelEgress, error) {
	return newNativeModelEgressWithDial(parent, privateDir, func(req *http.Request) string {
		return nativeModelDestinationForScope(req, scope)
	}, dial)
}

func newNativeModelEgressWithDial(parent context.Context, privateDir string, destination func(*http.Request) string, dial nativeModelDial) (*nativeModelEgress, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(privateDir)
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !filepath.IsAbs(privateDir) || !info.IsDir() || info.Mode().Perm()&0077 != 0 || owner.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("模型代理目录必须由当前用户独占")
	}
	dir, err := os.MkdirTemp(privateDir, "m-")
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "model.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, errors.Join(err, os.Remove(dir))
	}
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, errors.Join(err, listener.Close(), os.Remove(dir))
	}
	return modelEgressOnListener(parent, listener, socket, destination, dial), nil
}

func nativeModelEgressOnListener(parent context.Context, listener net.Listener, socket string, scope nativeModelEgressScope, dial nativeModelDial) *nativeModelEgress {
	return nativeEgressOnListener(parent, listener, socket, func(req *http.Request) string {
		return nativeModelDestinationForScope(req, scope)
	}, dial, true)
}

func modelEgressOnListener(parent context.Context, listener net.Listener, socket string, destination func(*http.Request) string, dial nativeModelDial) *nativeModelEgress {
	return nativeEgressOnListener(parent, listener, socket, destination, dial, true)
}

func nativeEgressOnListener(parent context.Context, listener net.Listener, socket string, destination func(*http.Request) string, dial nativeModelDial, modelOnly bool) *nativeModelEgress {
	ctx, cancel := context.WithCancel(parent)
	egress := &nativeModelEgress{
		SocketPath:  socket,
		ctx:         ctx,
		cancel:      cancel,
		listener:    listener,
		served:      make(chan struct{}),
		dial:        dial,
		destination: destination,
		modelOnly:   modelOnly,
		active:      make(map[*nativeModelTunnel]struct{}),
	}
	egress.server = &http.Server{
		Handler:                      http.HandlerFunc(egress.connect),
		ErrorLog:                     log.New(io.Discard, "", 0),
		MaxHeaderBytes:               4096,
		ReadHeaderTimeout:            5 * time.Second,
		IdleTimeout:                  5 * time.Second,
		DisableGeneralOptionsHandler: true,
	}
	go func() {
		defer close(egress.served)
		_ = egress.server.Serve(listener)
	}()
	context.AfterFunc(ctx, func() { _ = egress.Close() })
	return egress
}

func nativeModelTunnelAddress(req *http.Request) string {
	if req.Method != http.MethodConnect || req.Proto != "HTTP/1.1" ||
		req.ContentLength != 0 || len(req.TransferEncoding) != 0 ||
		req.URL.Scheme != "" || req.URL.User != nil || req.URL.Path != "" ||
		req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" ||
		req.Host != req.RequestURI || req.URL.Host != req.RequestURI {
		return ""
	}
	return req.RequestURI
}

func nativeModelDestinationForScope(req *http.Request, scope nativeModelEgressScope) string {
	address := nativeModelTunnelAddress(req)
	switch address {
	case "chatgpt.com:443":
		if scope == nativeChatGPTOnly || scope == nativeChatGPTAndAPI {
			return address
		}
	case "api.openai.com:443":
		if scope == nativeChatGPTAndAPI {
			return address
		}
	}
	return ""
}

func (egress *nativeModelEgress) connect(w http.ResponseWriter, req *http.Request) {
	var gateway *piLocalGateway
	if req.Method == http.MethodPost {
		gateway = egress.piLocal.Load()
		if auth := egress.piAuth.Load(); auth != nil && req.Header.Get("Proxy-Authorization") != auth {
			http.Error(w, "模型转发身份不符", http.StatusForbidden)
			return
		}
	}
	destination := egress.destination(req)
	egress.mu.Lock()
	browser := egress.browser
	if destination == "" && gateway == nil && browser == nil {
		egress.mu.Unlock()
		if addr := nativeModelTunnelAddress(req); egress.modelOnly && (addr == "auth.openai.com:443" || addr == "oauth2.googleapis.com:443") {
			egress.oauthBlock.Store(true)
		}
		http.Error(w, "代理出口未授权", http.StatusForbidden)
		return
	}
	if egress.closed || egress.pending == nativeModelEgressMaxHandlers {
		egress.mu.Unlock()
		http.Error(w, "代理出口暂不可用", http.StatusServiceUnavailable)
		return
	}
	egress.pending++
	egress.handlers.Add(1)
	egress.mu.Unlock()
	defer func() {
		egress.mu.Lock()
		egress.pending--
		egress.mu.Unlock()
		egress.handlers.Done()
	}()

	if browser != nil {
		browser.ServeHTTP(w, req)
		return
	}
	if gateway != nil {
		gateway.serve(w, req)
		return
	}
	upstream, err := egress.dial(egress.ctx, "tcp", destination)
	if err != nil {
		if errors.Is(err, domain.Forbidden) {
			http.Error(w, "代理目的地未授权", http.StatusForbidden)
			return
		}
		http.Error(w, "无法连接上游服务", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "代理出口暂不可用", http.StatusServiceUnavailable)
		return
	}
	client, stream, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	tunnel := &nativeModelTunnel{client: client, upstream: upstream}
	egress.mu.Lock()
	if egress.closed || egress.browser != nil {
		egress.mu.Unlock()
		return
	}
	egress.active[tunnel] = struct{}{}
	egress.mu.Unlock()
	defer func() {
		egress.mu.Lock()
		delete(egress.active, tunnel)
		egress.mu.Unlock()
	}()
	if err := client.SetDeadline(time.Time{}); err != nil {
		return
	}
	if _, err := stream.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := stream.Flush(); err != nil {
		return
	}
	copyNativeModelTunnel(client, upstream, stream.Reader)
}

func copyNativeModelTunnel(client, upstream net.Conn, clientReader io.Reader) {
	copyDirection := func(destination net.Conn, source io.Reader) {
		if _, err := io.Copy(destination, source); err != nil {
			_ = client.Close()
			_ = upstream.Close()
			return
		}
		if half, ok := destination.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		} else {
			_ = destination.Close()
		}
	}
	outgoing := make(chan struct{})
	go func() {
		copyDirection(upstream, clientReader)
		close(outgoing)
	}()
	copyDirection(client, upstream)
	<-outgoing
}

func (egress *nativeModelEgress) Close() error {
	egress.closeOnce.Do(func() {
		egress.quiesce()
		egress.cancel()
		serverErr := egress.server.Close()
		listenerErr := egress.listener.Close()
		if errors.Is(serverErr, net.ErrClosed) {
			serverErr = nil
		}
		if errors.Is(listenerErr, net.ErrClosed) {
			listenerErr = nil
		}
		<-egress.served
		egress.handlers.Wait()
		var removeErr error
		if egress.SocketPath != "" {
			removeErr = os.Remove(filepath.Dir(egress.SocketPath))
			if os.IsNotExist(removeErr) {
				removeErr = nil
			}
		}
		egress.closeErr = errors.Join(listenerErr, serverErr, removeErr)
	})
	return egress.closeErr
}

func (egress *nativeModelEgress) quiesce() {
	egress.mu.Lock()
	defer egress.mu.Unlock()
	egress.closed = true
	egress.closeTunnels()
}

func (egress *nativeModelEgress) onlyBrowser(browser http.Handler) bool {
	egress.mu.Lock()
	defer egress.mu.Unlock()
	if egress.closed || egress.browser != nil || !egress.modelOnly || browser == nil {
		return false
	}
	egress.browser = browser
	egress.closeTunnels()
	return true
}

func (egress *nativeModelEgress) closeTunnels() {
	for tunnel := range egress.active {
		_ = tunnel.client.Close()
		_ = tunnel.upstream.Close()
	}
}
