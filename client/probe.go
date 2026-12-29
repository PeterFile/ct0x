package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"agentworkspace/client/shell"
	"agentworkspace/internal/remote/mesh"
)

var (
	identityFailure = errors.New("无法验证主机或设备身份，请在局域网检查配对")
	grantFailure    = errors.New("公网配置不可用，请在局域网重新同步")
	directFailure   = errors.New("暂时无法直连，请检查主机和网络，或回到同一局域网同步配置")
	relayFailure    = errors.New("暂时无法通过公网连接，请检查主机和自管中继，或回到同一局域网同步配置")
)

type meshNode interface {
	Dial(context.Context) (net.Conn, error)
	Direct(context.Context) bool
	Path(context.Context) string
	Close() error
}

type directPeer struct {
	address string
	dial    func(context.Context, string, string) (net.Conn, error)
}

func (p directPeer) Dial(ctx context.Context) (net.Conn, error) {
	return p.dial(ctx, "tcp", p.address)
}

func (p directPeer) Direct(ctx context.Context) bool {
	return ctx.Err() == nil
}

func (p directPeer) Path(ctx context.Context) string {
	if p.Direct(ctx) {
		return "direct"
	}
	return ""
}

func (directPeer) Close() error { return nil }

type publicMode struct {
	epoch string
	relay bool
}

func (m publicMode) offline() error {
	if m.relay {
		return relayFailure
	}
	return directFailure
}

type endpoint struct {
	address string
	node    meshNode
	path    string
	mode    publicMode
}

func (e endpoint) meshPath(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	path := e.node.Path(ctx)
	if ctx.Err() != nil {
		return ""
	}
	return path
}

func (s *control) dial(ctx context.Context, e endpoint) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var raw net.Conn
	var err error
	if e.node != nil {
		if e.meshPath(ctx) != e.path {
			return nil, e.mode.offline()
		}
		raw, err = e.node.Dial(ctx)
	} else {
		if !s.links.valid(e.address) {
			return nil, unreachable
		}
		raw, err = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", e.address)
	}
	if err != nil {
		return nil, unreachable
	}
	cfg := s.tls.Clone()
	sent := false
	cfg.GetClientCertificate = func(req *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		cert := &cfg.Certificates[0]
		if req.SupportsCertificate(cert) != nil {
			return nil, identityFailure
		}
		sent = true
		return cert, nil
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, probeFailure(err)
	}
	if !sent {
		raw.Close()
		return nil, identityFailure
	}
	if e.node != nil && e.meshPath(ctx) != e.path {
		raw.Close()
		return nil, e.mode.offline()
	}
	return conn, nil
}

func authenticationError(err error) bool {
	var op *net.OpError
	return errors.Is(err, identityFailure) || errors.As(err, &op) && (op.Op == "remote error" || op.Op == "local error")
}

func probeFailure(err error) error {
	if authenticationError(err) {
		return identityFailure
	}
	var op *net.OpError
	if errors.Is(err, unreachable) || errors.Is(err, directFailure) || errors.Is(err, relayFailure) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &op) && (op.Op == "read" || op.Op == "write") {
		return unreachable
	}
	return identityFailure
}

func readProbe(ctx context.Context, t *http.Transport, path string, data any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+shell.ServerName+"/_ct0x/"+path, nil)
	if err != nil {
		return identityFailure
	}
	resp, err := t.RoundTrip(req)
	if err != nil {
		return probeFailure(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusServiceUnavailable:
		if path == "network" {
			return grantFailure
		}
		return identityFailure
	case http.StatusNotFound:
		return errLegacy
	case http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
		if err != nil {
			return probeFailure(err)
		}
		if len(body) > 4096 || json.Unmarshal(body, data) != nil {
			return grantFailure
		}
		return nil
	default:
		return identityFailure
	}
}

var errLegacy = errors.New("主机仅支持局域网")

func (s *control) probe(ctx context.Context, e endpoint) (mesh.Grant, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	t := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
		return s.dial(ctx, e)
	}, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	defer t.CloseIdleConnections()
	var result struct {
		Path  string
		Epoch *string
		Relay bool
	}
	var zero mesh.Grant
	err := readProbe(ctx, t, "path", &result)
	if err == errLegacy && e.node == nil {
		return zero, nil
	}
	if err != nil {
		if err == unreachable {
			return zero, unreachable
		}
		return zero, identityFailure
	}
	if result.Epoch == nil {
		return zero, identityFailure
	}
	mode := publicMode{epoch: *result.Epoch, relay: result.Relay}
	if e.node != nil {
		if result.Path != "direct" {
			return zero, identityFailure
		}
		if mode.epoch == "" || mode != e.mode {
			return zero, grantFailure
		}
		if e.meshPath(ctx) != e.path {
			return zero, e.mode.offline()
		}
		return zero, nil
	}
	if result.Path != "lan" {
		return zero, identityFailure
	}
	var g mesh.Grant
	err = readProbe(ctx, t, "network", &g)
	if err == unreachable && mode.epoch != "" && mode == e.mode {
		return zero, unreachable
	}
	if err == errLegacy {
		return zero, nil
	}
	if err == identityFailure {
		return zero, identityFailure
	}
	if err != nil || g.Epoch != mode.epoch || g.Relay != mode.relay || g != zero && !validGrant(g) {
		return zero, grantFailure
	}
	return g, nil
}

func validGrant(g mesh.Grant) bool {
	return g.Address != mesh.HostIP && mesh.Validate(g) == nil
}

func (s *control) findLAN(ctx context.Context, h host, cached publicMode) (endpoint, mesh.Grant, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	tried := make(map[string]bool)
	failure := unreachable
	try := func(address string) (endpoint, mesh.Grant, error) {
		e := endpoint{address: address, path: "lan", mode: cached}
		if tried[address] || ctx.Err() != nil {
			return e, mesh.Grant{}, unreachable
		}
		tried[address] = true
		g, err := s.probe(ctx, e)
		if err == identityFailure {
			failure = identityFailure
		}
		return e, g, err
	}
	if e, g, err := try(h.Address); err == nil || err == grantFailure {
		return e, g, err
	}
	if s.links.discover != nil && ctx.Err() == nil {
		addresses, _ := s.links.discover(ctx, h.Root)
		for _, address := range addresses {
			if e, g, err := try(address); err == nil || err == grantFailure {
				return e, g, err
			}
		}
	}
	return endpoint{}, mesh.Grant{}, failure
}
