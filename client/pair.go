package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/client/shell"
)

type network struct {
	valid    func(string) bool
	discover func(context.Context, []byte) ([]string, error)
}

type invitation struct {
	Version int    `json:"v"`
	Root    []byte `json:"root"`
	Pair    string `json:"pair"`
	Address string `json:"address"`
	Ticket  string `json:"ticket"`
}

type enrollment struct {
	code    invitation
	root    *x509.Certificate
	private ed25519.PrivateKey
	device  label
}

var invalidCode = errors.New("配对二维码无效，请在主机重新生成")
var unreachable = errors.New("无法连接已配对的主机")

func fingerprint(der []byte) string { return fmt.Sprintf("%x", sha256.Sum256(der)) }

func (n network) prepare(raw, name string) (*enrollment, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return nil, errors.New("请输入不超过 64 个字符的设备名")
	}
	var code invitation
	if len(raw) > 4096 || json.Unmarshal([]byte(raw), &code) != nil || code.Version != 1 || len(code.Ticket) < 26 || len(code.Ticket) > 128 {
		return nil, invalidCode
	}
	pair, err := netip.ParseAddrPort(code.Pair)
	address, parseErr := netip.ParseAddrPort(code.Address)
	if err != nil || parseErr != nil || pair.Addr() != address.Addr() || pair == address || !n.valid(code.Pair) || !n.valid(code.Address) {
		return nil, errors.New("主机地址不可用，请确认两台设备在同一局域网")
	}
	root, err := x509.ParseCertificate(code.Root)
	if err != nil || !root.IsCA || root.CheckSignatureFrom(root) != nil {
		return nil, invalidCode
	}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, errors.New("无法生成设备身份")
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, errors.New("无法读取设备公钥")
	}
	return &enrollment{code: code, root: root, private: private, device: label{ID: fingerprint(der), Name: name}}, nil
}

func (n network) enroll(ctx context.Context, e *enrollment) (host, error) {
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: fingerprint([]byte(e.code.Ticket))}}, e.private)
	if err != nil {
		return host{}, errors.New("无法签署配对申请")
	}
	body, _ := json.Marshal(struct {
		Ticket string `json:"ticket"`
		Name   string `json:"name"`
		CSR    []byte `json:"csr"`
	}{e.code.Ticket, e.device.Name, csr})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+shell.ServerName+"/pair", bytes.NewReader(body))
	if err != nil {
		return host{}, invalidCode
	}
	req.Header.Set("Content-Type", "application/json")
	roots := x509.NewCertPool()
	roots.AddCert(e.root)
	transport := &http.Transport{
		DisableKeepAlives:   true,
		TLSClientConfig:     &tls.Config{RootCAs: roots, ServerName: shell.ServerName, MinVersion: tls.VersionTLS13},
		TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if !n.valid(e.code.Pair) {
				return nil, invalidCode
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", e.code.Pair)
		},
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return host{}, errors.New("无法验证或连接主机，请重新扫码")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return host{}, errors.New("主机未批准申请或二维码已失效，请重新扫码")
	}
	var result struct {
		Certificate []byte `json:"certificate"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	if err != nil || len(raw) > 16384 || json.Unmarshal(raw, &result) != nil {
		return host{}, errors.New("主机返回的设备证书无效")
	}
	return host{Root: e.code.Root, Address: e.code.Address, Certificate: result.Certificate, Device: e.device.ID}, nil
}

func (c *client) dial(ctx context.Context, cfg *tls.Config, h host) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	dial := func(address string) (net.Conn, error) {
		if !c.links.valid(address) {
			return nil, unreachable
		}
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: cfg}
		return d.DialContext(ctx, "tcp4", address)
	}
	id := fingerprint(h.Root)
	c.mu.Lock()
	current := c.book.Hosts[id]
	active := c.book.Active == id && current.Device == h.Device
	c.mu.Unlock()
	if !active || ctx.Err() != nil {
		return nil, unreachable
	}
	if conn, err := dial(current.Address); err == nil {
		return conn, nil
	}
	c.mu.Lock()
	if ready := c.finding; ready != nil || c.book.Hosts[id].Address != current.Address {
		c.mu.Unlock()
		if ready != nil {
			select {
			case <-ctx.Done():
				return nil, unreachable
			case <-ready:
			}
		}
		c.mu.Lock()
		updated := c.book.Hosts[id]
		same := c.book.Active == id && updated.Device == h.Device
		c.mu.Unlock()
		if !same || updated.Address == current.Address {
			return nil, unreachable
		}
		return dial(updated.Address)
	}
	c.finding = make(chan struct{})
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		close(c.finding)
		c.finding = nil
		c.mu.Unlock()
	}()
	addresses, err := c.links.discover(ctx, h.Root)
	if err != nil {
		return nil, unreachable
	}
	for _, addr := range addresses {
		if ctx.Err() != nil {
			break
		}
		if addr == current.Address {
			continue
		}
		conn, err := dial(addr)
		if err != nil {
			continue
		}
		c.mu.Lock()
		if c.book.Active != id || c.book.Hosts[id].Device != h.Device || ctx.Err() != nil {
			c.mu.Unlock()
			conn.Close()
			return nil, unreachable
		}
		current.Address = addr
		c.book.Hosts[id] = current
		if c.save() != nil {
			c.warning = "未能保存主机的新地址，下次连接将重新查找"
		}
		c.mu.Unlock()
		return conn, nil
	}
	return nil, unreachable
}
