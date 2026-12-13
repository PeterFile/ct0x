//go:build darwin || linux

package provider

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

type adapterProxyConfig struct {
	modelHTTPSHost      string
	modelHTTPSHosts     []string
	modelLoopbackTarget *url.URL
	openCodeModel       *openCodeLocalModel
	mcpURL              string
	mcpToken            string
	allowPublicEgress   bool
	dial                nativeModelDial
	requestTimeout      time.Duration
}

type adapterProxy struct {
	cfg         adapterProxyConfig
	mcpEndpoint *url.URL
	ctx         context.Context
	cancel      context.CancelFunc
	listener    net.Listener
	server      *http.Server
	transport   *http.Transport
	served      chan struct{}
	mu          sync.Mutex
	closed      bool
	active      map[net.Conn]struct{}
	wg          sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

func newAdapterProxyOnListener(parent context.Context, listener net.Listener, cfg adapterProxyConfig) (*adapterProxy, error) {
	if cfg.mcpURL != "" {
		parsed, err := url.Parse(cfg.mcpURL)
		if err != nil || parsed.Scheme != "http" || parsed.Host == "" || !mcpLoopback(parsed.Hostname()) || cfg.mcpToken == "" {
			return nil, errors.Join(domain.Invalid, listener.Close())
		}
		cfg.mcpURL = parsed.String()
		ctx, cancel := context.WithCancel(parent)
		proxy := newAdapterProxyInstance(ctx, cancel, listener, parsed, cfg)
		return proxy, nil
	}
	ctx, cancel := context.WithCancel(parent)
	return newAdapterProxyInstance(ctx, cancel, listener, nil, cfg), nil
}

func newAdapterProxyInstance(ctx context.Context, cancel context.CancelFunc, listener net.Listener, mcpEndpoint *url.URL, cfg adapterProxyConfig) *adapterProxy {
	if cfg.requestTimeout <= 0 {
		cfg.requestTimeout = 10 * time.Minute
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(dialCtx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil || !mcpLoopback(host) {
				return nil, domain.Forbidden
			}
			return dialer.DialContext(dialCtx, network, address)
		},
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxConnsPerHost:        8,
		ResponseHeaderTimeout:  cfg.requestTimeout,
		MaxResponseHeaderBytes: 64 << 10,
	}
	proxy := &adapterProxy{
		cfg:         cfg,
		mcpEndpoint: mcpEndpoint,
		ctx:         ctx,
		cancel:      cancel,
		listener:    listener,
		transport:   transport,
		served:      make(chan struct{}),
		active:      make(map[net.Conn]struct{}),
	}
	proxy.server = &http.Server{
		Handler:                      http.HandlerFunc(proxy.handle),
		ErrorLog:                     log.New(io.Discard, "", 0),
		MaxHeaderBytes:               64 << 10,
		ReadHeaderTimeout:            5 * time.Second,
		WriteTimeout:                 cfg.requestTimeout + 5*time.Second,
		IdleTimeout:                  30 * time.Second,
		DisableGeneralOptionsHandler: true,
	}
	go func() {
		defer close(proxy.served)
		_ = proxy.server.Serve(listener)
	}()
	context.AfterFunc(ctx, func() { _ = proxy.Close() })
	return proxy
}

func (p *adapterProxy) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		for conn := range p.active {
			_ = conn.Close()
		}
		p.mu.Unlock()
		p.cancel()
		serverErr := p.server.Close()
		listenerErr := p.listener.Close()
		if errors.Is(serverErr, net.ErrClosed) {
			serverErr = nil
		}
		if errors.Is(listenerErr, net.ErrClosed) {
			listenerErr = nil
		}
		p.transport.CloseIdleConnections()
		<-p.served
		p.wg.Wait()
		p.closeErr = errors.Join(listenerErr, serverErr)
	})
	return p.closeErr
}

func (p *adapterProxy) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	if p.mcpEndpoint != nil && r.URL.Path == p.mcpEndpoint.Path && r.URL.RawQuery == "" {
		p.handleMCP(w, r)
		return
	}
	if p.cfg.openCodeModel != nil {
		p.handleOpenCodeModel(w, r)
		return
	}
	if p.cfg.modelLoopbackTarget != nil && p.allowedModelPath(r.URL.Path) {
		p.handleLoopbackModel(w, r)
		return
	}
	http.Error(w, "代理目的地未授权", http.StatusForbidden)
}

func (p *adapterProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	destination := nativeModelTunnelAddress(r)
	if destination == "" {
		http.Error(w, "代理请求格式不受支持", http.StatusForbidden)
		return
	}
	var upstream net.Conn
	var err error
	switch {
	case p.allowedHTTPSHost(destination):
		if p.cfg.dial != nil {
			upstream, err = p.cfg.dial(p.ctx, "tcp", destination)
		} else {
			upstream, err = p.dialModelHTTPS(p.ctx, destination)
		}
	case p.cfg.allowPublicEgress:
		upstream, err = publicEgressConnect(p.ctx, destination)
	default:
		http.Error(w, "代理出口未授权", http.StatusForbidden)
		return
	}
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
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.active[client] = struct{}{}
	p.active[upstream] = struct{}{}
	p.wg.Add(1)
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.active, client)
		delete(p.active, upstream)
		p.mu.Unlock()
		p.wg.Done()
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

func (p *adapterProxy) allowedHTTPSHost(destination string) bool {
	if p.cfg.modelHTTPSHost != "" && strings.EqualFold(destination, p.cfg.modelHTTPSHost) {
		return true
	}
	for _, allowed := range p.cfg.modelHTTPSHosts {
		if allowed != "" && strings.EqualFold(destination, allowed) {
			return true
		}
	}
	return false
}

func (p *adapterProxy) dialModelHTTPS(ctx context.Context, destination string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(destination)
	if err != nil || port == "" {
		return nil, domain.Forbidden
	}
	if literal, err := netip.ParseAddr(host); err == nil {
		if !publicEgressAddress(literal.Unmap()) {
			return nil, domain.Forbidden
		}
	}
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ep, err := netip.ParseAddrPort(address)
			if err != nil || !publicEgressAddress(ep.Addr().Unmap()) {
				return domain.Forbidden
			}
			return nil
		},
	}
	return dialer.DialContext(ctx, "tcp", destination)
}

func (p *adapterProxy) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet && r.Method != http.MethodDelete {
		http.Error(w, "请求方法不受支持", http.StatusMethodNotAllowed)
		return
	}
	auth := r.Header.Values("Authorization")
	expected := "Bearer " + p.cfg.mcpToken
	if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte(expected)) != 1 {
		http.Error(w, "工作台 MCP 认证失败", http.StatusUnauthorized)
		return
	}
	target := p.mcpEndpoint.Scheme + "://" + p.mcpEndpoint.Host + p.mcpEndpoint.Path
	p.forwardHTTP(w, r, target, false)
}

func (p *adapterProxy) handleOpenCodeModel(w http.ResponseWriter, r *http.Request) {
	model := p.cfg.openCodeModel
	if r.Method != http.MethodPost || r.RequestURI != model.Path+"/chat/completions" || r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "请求不在本轮模型范围内", http.StatusForbidden)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil || !matchesModelID(data, model.id) {
		http.Error(w, "OpenCode 请求与所选模型不一致", http.StatusBadRequest)
		return
	}
	if token := p.cfg.mcpToken; token != "" {
		for _, name := range []string{"Authorization", "X-Api-Key", "Accept"} {
			if strings.Contains(r.Header.Get(name), token) {
				http.Error(w, "工作台凭据不能用于请求模型", http.StatusForbidden)
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), p.cfg.requestTimeout)
	defer cancel()
	transport := &http.Transport{DialContext: model.dial, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	resp, err := model.post(ctx, transport, data, r.Header)
	if err != nil {
		model.unreachable.Store(true)
		http.Error(w, openCodeUnreachable, http.StatusBadRequest)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "OpenCode 模型服务返回了未授权的重定向", http.StatusBadRequest)
		return
	}
	writeAdapterResponse(w, resp)
}

func (p *adapterProxy) handleLoopbackModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "请求方法不受支持", http.StatusMethodNotAllowed)
		return
	}
	if strings.ContainsAny(r.URL.RawQuery, "\r\n") {
		http.Error(w, "模型请求参数不受支持", http.StatusBadRequest)
		return
	}
	target := &url.URL{
		Scheme:   p.cfg.modelLoopbackTarget.Scheme,
		Host:     p.cfg.modelLoopbackTarget.Host,
		Path:     path.Clean(r.URL.Path),
		RawQuery: r.URL.RawQuery,
	}
	p.forwardHTTP(w, r, target.String(), true)
}

func (p *adapterProxy) allowedModelPath(rawPath string) bool {
	if rawPath == "" || strings.Contains(rawPath, "..") || strings.ContainsAny(rawPath, "\r\n\x00") {
		return false
	}
	cleaned := path.Clean(rawPath)
	base := strings.TrimSuffix(path.Clean(p.cfg.modelLoopbackTarget.Path), "/")
	if base == "" || base == "." {
		base = "/v1"
	}
	return cleaned == base || strings.HasPrefix(cleaned, base+"/")
}

func (p *adapterProxy) forwardHTTP(w http.ResponseWriter, in *http.Request, target string, modelHeaders bool) {
	ctx, cancel := context.WithTimeout(in.Context(), p.cfg.requestTimeout)
	defer cancel()
	outReq, err := http.NewRequestWithContext(ctx, in.Method, target, in.Body)
	if err != nil {
		http.Error(w, "无法构造转发请求", http.StatusBadGateway)
		return
	}
	copyProxyHeaders(outReq.Header, in.Header, modelHeaders)
	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, "上游服务暂不可用", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	writeAdapterResponse(w, resp)
}

func writeAdapterResponse(w http.ResponseWriter, resp *http.Response) {
	for k, values := range resp.Header {
		if isHopHeader(k) {
			continue
		}
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	flushable, canFlush := w.(http.Flusher)
	if canFlush {
		flushable.Flush()
	}
	buf := make([]byte, 16<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			if canFlush {
				flushable.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

func copyProxyHeaders(dst, src http.Header, modelHeaders bool) {
	for k, values := range src {
		if isHopHeader(k) {
			continue
		}
		lower := strings.ToLower(k)
		if lower == "cookie" || lower == "proxy-authorization" || lower == "proxy-connection" {
			continue
		}
		if !modelHeaders && lower != "authorization" && lower != "content-type" && lower != "accept" && lower != "mcp-protocol-version" && lower != "mcp-session-id" {
			continue
		}
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

func isHopHeader(name string) bool {
	switch strings.ToLower(name) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailers", "transfer-encoding", "upgrade":
		return true
	}
	return false
}
