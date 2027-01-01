package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

type deviceKey struct{}

func DeviceID(ctx context.Context) string {
	d, _ := ctx.Value(deviceKey{}).(device)
	return d.ID
}

func WorkspaceAccess(ctx context.Context) bool {
	d, _ := ctx.Value(deviceKey{}).(device)
	return d.Workspace
}

type peerKey struct{}

type peer struct {
	raw    net.Conn
	id     string
	cancel context.CancelFunc
}

func (p *peer) close() {
	p.cancel()
	p.raw.Close()
}

type endpoint struct {
	net.Listener
	peers   map[net.Conn]*peer
	stopped bool
}

func (e *endpoint) stop(except *peer) {
	e.stopped = true
	for _, p := range e.peers {
		if p != except {
			p.close()
		}
	}
	e.Close()
}

func (e *endpoint) connections(ids map[string]bool) {
	for _, p := range e.peers {
		if p.id != "" {
			ids[p.id] = true
		}
	}
}

func (e *endpoint) revoke(id string) {
	for _, p := range e.peers {
		if p.id == id {
			p.id = ""
			p.close()
		}
	}
}

func (m *Manager) serve(ln net.Listener, ca *authority, inv *invitation) *endpoint {
	e := &endpoint{Listener: ln, peers: make(map[net.Conn]*peer)}
	options := &tls.Config{
		Certificates: []tls.Certificate{ca.server},
		MinVersion:   tls.VersionTLS13, SessionTicketsDisabled: true,
	}
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10, DisableGeneralOptionsHandler: true,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	limit := 128
	if inv != nil {
		limit = 8
		srv.SetKeepAlivesEnabled(false)
		srv.WriteTimeout = pairLifetime + 15*time.Second
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.pair(w, r, inv) })
	} else {
		options.ClientAuth = tls.RequireAndVerifyClientCert
		options.ClientCAs = x509.NewCertPool()
		options.ClientCAs.AddCert(ca.root)
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.authorize(w, r, e) })
	}
	srv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		m.mu.Lock()
		defer m.mu.Unlock()
		raw := c.(*tls.Conn).NetConn()
		if e.stopped || len(e.peers) >= limit {
			raw.Close()
			return ctx
		}
		if inv != nil {
			inv.attempts++
			if inv.attempts > 32 {
				raw.Close()
				if inv.pending == nil && inv == m.invite {
					m.finish(nil)
				}
				return ctx
			}
		}
		ctx, cancel := context.WithCancel(ctx)
		p := &peer{raw: raw, cancel: cancel}
		e.peers[raw] = p
		return context.WithValue(ctx, peerKey{}, p)
	}
	srv.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateClosed || state == http.StateHijacked {
			m.mu.Lock()
			raw := c.(*tls.Conn).NetConn()
			if p := e.peers[raw]; p != nil {
				p.cancel()
				delete(e.peers, raw)
			}
			m.mu.Unlock()
		}
	}
	options.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != serverName {
			return nil, errors.New("主机名称不匹配")
		}
		if inv != nil {
			return nil, nil
		}
		raw := hello.Conn
		cfg := options.Clone()
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			p := e.peers[raw]
			if e.stopped || p == nil || len(cs.PeerCertificates) == 0 {
				return errors.New("设备连接已关闭")
			}
			leaf := cs.PeerCertificates[0]
			d := m.state.Devices[digest(leaf.RawSubjectPublicKeyInfo)]
			if d.Leaf != digest(leaf.Raw) {
				return errors.New("设备尚未登记或已移除")
			}
			if a := m.public; a != nil && a.api == e && (a.grant.Relay || a.grant.Direct != "") &&
				(d.Address == 0 || d.PublicEpoch != a.grant.Epoch) {
				return errors.New("公网设置已更改，请回到局域网重新同步")
			}
			p.id = d.ID
			return nil
		}
		return cfg, nil
	}
	go func() {
		srv.Serve(tls.NewListener(ln, options))
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.public != nil && m.public.api == e {
			e.stop(nil)
			m.public.api = nil
			m.publicError = publicUnavailable
		}
	}()
	return e
}

func (m *Manager) authorize(w http.ResponseWriter, r *http.Request, e *endpoint) {
	p, _ := r.Context().Value(peerKey{}).(*peer)
	if p == nil || r.Host != serverName || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || r.URL.IsAbs() {
		http.Error(w, "设备连接无效", http.StatusForbidden)
		return
	}
	m.mu.Lock()
	d := m.state.Devices[p.id]
	leaf := r.TLS.PeerCertificates[0]
	now := time.Now()
	local := m.host != nil && m.host.api == e
	direct := m.public != nil && m.public.api == e
	allowed := (local || direct) && !e.stopped && e.peers[p.raw] == p && r.Context().Err() == nil &&
		d.Leaf == digest(leaf.Raw) && now.Before(leaf.NotAfter) && !now.Before(leaf.NotBefore)
	if !allowed {
		m.mu.Unlock()
		http.Error(w, "设备未登记或已移除", http.StatusForbidden)
		return
	}
	m.active.Add(1)
	defer m.active.Done()
	last, _ := time.Parse(time.RFC3339, d.LastSeen)
	if now.Sub(last) >= time.Minute {
		d.LastSeen = now.UTC().Format(time.RFC3339)
		m.store(d)
	}
	if strings.HasPrefix(r.URL.Path, "/_ct0x") {
		result, err := m.probe(r, local, d)
		m.mu.Unlock()
		writeProbe(w, result, err)
		return
	}
	m.mu.Unlock()
	m.business.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, d.device)))
}
