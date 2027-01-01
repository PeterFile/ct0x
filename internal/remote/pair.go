package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/skip2/go-qrcode"
)

const pairLifetime = 2 * time.Minute

type invitation struct {
	id, ticketHash string
	expires        time.Time
	timer          *time.Timer
	endpoint       *endpoint
	pending        *applicant
	result         chan []byte
	attempts       int
}

type applicant struct {
	device
	pub  ed25519.PublicKey
	peer *peer
	ctx  context.Context
}

type code struct {
	Version int    `json:"v"`
	Root    []byte `json:"root"`
	Pair    string `json:"pair"`
	Address string `json:"address"`
	Ticket  string `json:"ticket"`
}

func (m *Manager) begin(ticket string) (any, error) {
	if m.host == nil {
		return nil, errors.New("请先开启远程访问")
	}
	if m.invite != nil {
		return nil, errors.New("请先完成或取消当前配对")
	}
	ln, err := m.network.listen(m.host.iface, 0)
	if err != nil {
		return nil, errNetwork
	}
	payload, _ := json.Marshal(code{1, m.state.Root, ln.Addr().String(), m.host.api.Addr().String(), ticket})
	image, err := qrcode.Encode(string(payload), qrcode.Medium, -6)
	if err != nil {
		ln.Close()
		return nil, errors.New("无法生成配对二维码")
	}
	inv := &invitation{
		id: rand.Text(), ticketHash: digest([]byte(ticket)),
		expires: time.Now().UTC().Add(pairLifetime),
		result:  make(chan []byte, 1),
	}
	m.invite = inv
	inv.endpoint = m.serve(ln, m.host.ca, inv)
	inv.timer = time.AfterFunc(pairLifetime, func() { m.cancel(inv) })
	return map[string]string{
		"qr":         "data:image/png;base64," + base64.StdEncoding.EncodeToString(image),
		"expires_at": inv.expires.Format(time.RFC3339), "invitation_id": inv.id,
	}, nil
}

func (m *Manager) cancel(inv *invitation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.invite == inv {
		m.finish(nil)
	}
}

func (m *Manager) finish(leaf []byte) {
	inv := m.invite
	m.invite = nil
	inv.timer.Stop()
	var receiver *peer
	if inv.pending != nil {
		receiver = inv.pending.peer
		inv.result <- leaf
	}
	inv.endpoint.stop(receiver)
}

func (m *Manager) decide(c command) error {
	inv := m.invite
	if inv == nil || inv.id != c.InvitationID {
		return errPending
	}
	if c.Action == "cancel" {
		m.finish(nil)
		return nil
	}
	p := inv.pending
	if p == nil || p.ID != c.ID {
		return errPending
	}
	if !time.Now().Before(inv.expires) || p.ctx.Err() != nil {
		m.finish(nil)
		return errPending
	}
	if c.Action == "reject" {
		m.finish(nil)
		return nil
	}
	leaf, err := m.host.ca.issue(p.pub, x509.ExtKeyUsageClientAuth)
	if err != nil {
		m.finish(nil)
		return errors.New("无法签发设备证书")
	}
	approved := p.device
	approved.Workspace = c.Action == "approve_workspace"
	if err := m.store(record{device: approved, Leaf: digest(leaf)}); err != nil {
		m.finish(nil)
		return err
	}
	m.finish(leaf)
	return nil
}

type application struct {
	Name   string `json:"name"`
	Ticket string `json:"ticket"`
	CSR    []byte `json:"csr"`
}

func (m *Manager) claim(inv *invitation, p *applicant) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inv != m.invite || inv.pending != nil || !time.Now().Before(inv.expires) || p.ctx.Err() != nil {
		return false
	}
	if _, known := m.state.Devices[p.ID]; known {
		return false
	}
	inv.pending = p
	return true
}

func (m *Manager) pair(w http.ResponseWriter, r *http.Request, inv *invitation) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	m.mu.Lock()
	valid := m.invite == inv && inv.pending == nil
	m.mu.Unlock()
	if !valid || r.Method != http.MethodPost || r.RequestURI != "/pair" || r.Host != serverName {
		failure(w, 403, "配对请求无效")
		return
	}
	var in application
	if !decode(w, r, &in, 8192) || subtle.ConstantTimeCompare([]byte(digest([]byte(in.Ticket))), []byte(inv.ticketHash)) != 1 {
		failure(w, 403, "配对请求无效")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) >= 0 {
		failure(w, 400, "设备名称无效")
		return
	}
	csr, err := x509.ParseCertificateRequest(in.CSR)
	if err != nil || csr.Subject.CommonName != inv.ticketHash || csr.SignatureAlgorithm != x509.PureEd25519 || csr.CheckSignature() != nil {
		failure(w, 403, "设备签名无效")
		return
	}
	pub, ok := csr.PublicKey.(ed25519.PublicKey)
	kind := r.Header.Get("X-CT0X-Device-Type")
	if kind != "mobile" && kind != "computer" {
		kind = ""
	}
	p := &applicant{device: device{ID: digest(csr.RawSubjectPublicKeyInfo), Name: name, Kind: kind}, pub: pub, ctx: r.Context(), peer: r.Context().Value(peerKey{}).(*peer)}
	if !ok || !m.claim(inv, p) {
		failure(w, 403, "配对请求已失效")
		return
	}
	select {
	case <-r.Context().Done():
		m.cancel(inv)
	case leaf := <-inv.result:
		if leaf == nil {
			failure(w, 403, "配对未获批准，请重新扫码")
			return
		}
		json.NewEncoder(w).Encode(map[string][]byte{"certificate": leaf})
	}
}
