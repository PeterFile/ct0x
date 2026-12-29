package shell

import (
	"bytes"
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const ServerName = "ct0x.internal"
const streamIdleTimeout = 30 * time.Second

type Profile struct {
	Root        *x509.Certificate
	Device      tls.Certificate
	DialContext func(context.Context, string, string) (net.Conn, error)
	Route       func(context.Context, bool) *Route
	DataDir     string
}

type upstream struct {
	fixed  *Route
	choose func(context.Context, bool) *Route
}

type Route struct {
	life        context.Context
	cancel      context.CancelFunc
	read, write *http.Transport
	failed      func(error)
}

func (p *Profile) TLSConfig() *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(p.Root)
	return &tls.Config{ServerName: ServerName, RootCAs: roots, Certificates: []tls.Certificate{p.Device}, MinVersion: tls.VersionTLS13}
}

func connect(p *Profile, state *storage) (*upstream, error) {
	invalid := errors.New("配对身份无效，请重新配对")
	key, ok := p.Device.PrivateKey.(crypto.Signer)
	if p.Root == nil || !p.Root.IsCA || !ok || len(p.Device.Certificate) == 0 || (p.DialContext == nil) == (p.Route == nil) || p.DataDir == "" {
		return nil, invalid
	}
	leaf, err := x509.ParseCertificate(p.Device.Certificate[0])
	if err != nil {
		return nil, invalid
	}
	pub, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil || !bytes.Equal(pub, leaf.RawSubjectPublicKeyInfo) {
		return nil, invalid
	}
	cfg := p.TLSConfig()
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: cfg.RootCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil, invalid
	}
	name := fmt.Sprintf("%x-%x.json", sha256.Sum256(p.Root.Raw), sha256.Sum256(pub))
	if err := state.load(filepath.Join(p.DataDir, "views", name)); err != nil {
		return nil, errors.New("无法读取此设备的客户端记录，请检查本地数据")
	}
	if p.Route != nil {
		return &upstream{choose: p.Route}, nil
	}
	return &upstream{fixed: newRoute(context.Background(), &http.Transport{DialContext: p.DialContext, TLSClientConfig: cfg}, nil, nil)}, nil
}

func NewRoute(parent context.Context, dialTLS func(context.Context) (net.Conn, error), failed func(error)) *Route {
	return newRoute(parent, &http.Transport{}, dialTLS, failed)
}

func newRoute(parent context.Context, read *http.Transport, dialTLS func(context.Context) (net.Conn, error), failed func(error)) *Route {
	life, cancel := context.WithCancel(parent)
	if dialTLS != nil {
		read.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx, stop := context.WithCancel(ctx)
			defer stop()
			detach := context.AfterFunc(life, stop)
			defer detach()
			if life.Err() != nil {
				return nil, context.Canceled
			}
			return dialTLS(ctx)
		}
	}
	read.TLSHandshakeTimeout = 10 * time.Second
	read.ResponseHeaderTimeout = 90 * time.Second
	read.IdleConnTimeout = 30 * time.Second
	write := read.Clone()
	write.DisableKeepAlives = true
	return &Route{life: life, cancel: cancel, read: read, write: write, failed: failed}
}

func (r *Route) Close() {
	r.cancel()
	r.read.CloseIdleConnections()
	r.write.CloseIdleConnections()
}

func (s *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u := s.fixed
	if s.choose != nil {
		u = s.choose(r.Context(), r.Method == http.MethodGet || r.Method == http.MethodHead)
	}
	if u == nil || u.life.Err() != nil {
		http.Error(w, "无法连接已配对的主机", http.StatusBadGateway)
		return
	}
	transport := u.read
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(u.life, cancel)
	defer stop()
	var idle *time.Timer
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		transport = u.write
	} else if r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/events") || strings.HasSuffix(r.URL.Path, "/stream")) {
		transport.CloseIdleConnections()
		idle = time.AfterFunc(streamIdleTimeout, cancel)
		defer idle.Stop()
	}
	out := r.Clone(ctx)
	out.RequestURI = ""
	out.Host = ServerName
	out.URL.Scheme = "https"
	out.URL.Host = ServerName
	out.Trailer = nil
	out.Header = make(http.Header)
	for _, header := range []string{"Accept", "Content-Type", "Idempotency-Key", "Last-Event-ID", "Range",
		"X-CT0X-Terminal-Window", "X-CT0X-Terminal-Stream", "X-CT0X-Terminal-Generation"} {
		for _, value := range r.Header.Values(header) {
			out.Header.Add(header, value)
		}
	}
	response, err := transport.RoundTrip(out)
	if err != nil {
		if u.failed != nil && r.Context().Err() == nil && u.life.Err() == nil {
			u.failed(err)
		}
		http.Error(w, "无法连接已配对的主机", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 && response.StatusCode < 400 {
		http.Error(w, "主机返回了不允许的响应", http.StatusBadGateway)
		return
	}
	for _, header := range []string{"Content-Type", "Content-Disposition", "Content-Range", "Accept-Ranges", "Content-Length"} {
		for _, value := range response.Header.Values(header) {
			w.Header().Add(header, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	if transport == u.write {
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
	}
	if _, err := io.Copy(flushingWriter{w, idle}, response.Body); err != nil {
		if u.failed != nil && r.Context().Err() == nil && u.life.Err() == nil {
			u.failed(err)
		}
		panic(http.ErrAbortHandler)
	}
}

type flushingWriter struct {
	http.ResponseWriter
	idle *time.Timer
}

func (w flushingWriter) Write(data []byte) (int, error) {
	if w.idle != nil && len(data) > 0 {
		w.idle.Reset(streamIdleTimeout)
	}
	n, err := w.ResponseWriter.Write(data)
	if err == nil {
		err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	return n, err
}
