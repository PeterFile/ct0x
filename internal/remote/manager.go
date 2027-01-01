package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"agentworkspace/internal/remote/lan"
	"agentworkspace/internal/remote/mesh"
)

type device struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind,omitempty"`
	LastSeen  string `json:"last_seen,omitempty"`
	Workspace bool   `json:"workspace,omitempty"`
}

type record struct {
	device
	Leaf        string `json:"leaf"`
	Address     uint8  `json:"address,omitempty"`
	PublicEpoch string `json:"relay_epoch,omitempty"`
}

type registry struct {
	TeamHostID  string            `json:"team_host_id,omitempty"`
	Root        []byte            `json:"root"`
	Interface   string            `json:"interface"`
	Port        uint16            `json:"port"`
	Public      string            `json:"public,omitempty"`
	RelayDigest string            `json:"relay_digest,omitempty"`
	Devices     map[string]record `json:"devices"`
}

type network struct {
	addresses  func(lan.Interface) []netip.Addr
	interfaces func() ([]lan.Interface, error)
	listen     func(lan.Interface, uint16) (net.Listener, error)
	advertise  func(lan.Interface, string, []byte) (io.Closer, error)
	direct     func(context.Context, mesh.Grant) (net.Listener, error)
}

type host struct {
	iface     lan.Interface
	ca        *authority
	api       *endpoint
	discovery io.Closer
}

type TerminalControl interface {
	RemoteTerminalControl() bool
	SetRemoteTerminalControl(bool)
	RevokeTerminalDevice(string)
}

type Manager struct {
	terminals   TerminalControl
	mu          sync.Mutex
	active      sync.WaitGroup
	monitor     *time.Timer
	network     network
	file        string
	state       registry
	business    http.Handler
	host        *host
	public      *publicAccess
	publicError string
	invite      *invitation
	problem     error
	closed      bool
}

var (
	errState   = errors.New("无法读取设备登记，请检查主机数据目录")
	errSave    = errors.New("无法保存设备登记，请检查主机数据目录")
	errNetwork = errors.New("无法启动局域网访问，请检查所选网络接口")
	errPending = errors.New("配对申请已失效或不匹配，请重新扫码")
	errCommand = errors.New("设备操作参数有误")
)

func New(dataDir string, business http.Handler, teamHostID string) *Manager {
	return open(dataDir, business, network{addresses: interfaceAddresses, interfaces: lan.Interfaces, listen: lan.ListenPort, advertise: lan.Advertise, direct: listenDirect}, teamHostID)
}

func open(dataDir string, business http.Handler, n network, teamHostID string) *Manager {
	m := &Manager{network: n, file: filepath.Join(dataDir, "remote", "devices.json"), business: business}
	m.terminals, _ = business.(TerminalControl)
	data, err := os.ReadFile(m.file)
	if errors.Is(err, os.ErrNotExist) {
		m.state.TeamHostID = teamHostID
		return m
	}
	if err != nil || json.Unmarshal(data, &m.state) != nil || m.state.TeamHostID != teamHostID ||
		len(m.state.Root) == 0 || m.state.Devices == nil {
		m.state = registry{}
		m.problem = errState
		return m
	}
	var taken [256]bool
	for id, item := range m.state.Devices {
		if id != item.ID || len(id) != 64 || (item.Leaf != "" && len(item.Leaf) != 64) {
			m.problem = errState
			return m
		}
		if a := item.Address; a != 0 {
			if a < 2 || a > 254 || taken[a] {
				m.problem = errState
				return m
			}
			taken[a] = true
		}
	}
	if name := m.state.Interface; name != "" {
		m.mu.Lock()
		go func() {
			defer m.mu.Unlock()
			m.problem = m.enable(name)
			if m.problem == nil || m.problem == errNetwork {
				m.restorePublic()
				m.watch()
			}
		}()
	}
	return m
}

func (m *Manager) save(next registry) error {
	dir := filepath.Dir(m.file)
	if os.MkdirAll(dir, 0700) != nil {
		return errSave
	}
	f, err := os.CreateTemp(dir, ".devices-*")
	if err != nil {
		return errSave
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(next); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(f.Name(), m.file) != nil {
		return errSave
	}
	m.state = next
	return nil
}

func (m *Manager) store(item record) error {
	next := m.state
	next.Devices = maps.Clone(next.Devices)
	next.Devices[item.ID] = item
	return m.save(next)
}

func (m *Manager) enable(name string) error {
	if m.monitor != nil && name != m.state.Interface {
		return errors.New("请先关闭远程访问，再切换网络接口")
	}
	if m.host != nil {
		return nil
	}
	links, err := m.network.interfaces()
	i := slices.IndexFunc(links, func(link lan.Interface) bool { return link.Name == name })
	if err != nil || i < 0 {
		return errNetwork
	}
	iface := links[i]
	ln, err := m.network.listen(iface, m.state.Port)
	if err != nil && m.state.Port != 0 {
		ln, err = m.network.listen(iface, 0)
	}
	if err != nil {
		return errNetwork
	}
	addr, err := netip.ParseAddrPort(ln.Addr().String())
	if err != nil {
		ln.Close()
		return errNetwork
	}
	ca, err := hostIdentity(m.state.Root)
	if err != nil {
		ln.Close()
		return err
	}
	next := m.state
	next.Interface = name
	next.Port = addr.Port()
	next.Root = ca.root.Raw
	if next.Devices == nil {
		next.Devices = make(map[string]record)
	}
	discovery, err := m.network.advertise(iface, addr.String(), next.Root)
	if err != nil {
		ln.Close()
		return errNetwork
	}
	if err = m.save(next); err != nil {
		discovery.Close()
		ln.Close()
		return err
	}
	m.host = &host{iface: iface, ca: ca, discovery: discovery}
	m.host.api = m.serve(ln, ca, nil)
	return nil
}

func (m *Manager) watch() {
	const interval = 2 * time.Second
	if m.monitor != nil {
		m.monitor.Reset(interval)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(interval, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.monitor != timer {
			return
		}
		if m.host != nil {
			links, err := m.network.interfaces()
			if err != nil || !slices.Contains(links, m.host.iface) {
				m.unbind()
			}
		}
		if m.host == nil {
			m.problem = m.enable(m.state.Interface)
		}
		m.refreshPublic()
		timer.Reset(interval)
	})
	m.monitor = timer
}

func (m *Manager) stop() {
	if m.monitor != nil {
		m.monitor.Stop()
		m.monitor = nil
	}
	m.unbind()
	m.stopPublic()
}

func (m *Manager) unbind() {
	if m.invite != nil {
		if p := m.invite.pending; p != nil {
			p.peer.close()
		}
		m.finish(nil)
	}
	if m.host != nil {
		m.host.api.stop(nil)
		m.host.discovery.Close()
		m.host = nil
	}
	if m.terminals != nil {
		m.terminals.SetRemoteTerminalControl(false)
	}
}

func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	m.stop()
	m.mu.Unlock()
	m.active.Wait()
	return nil
}

func (m *Manager) disconnect(id string, remove bool) error {
	d := m.state.Devices[id]
	if d.Leaf == "" {
		return errors.New("该设备未登记或已移除")
	}
	if remove {
		if err := m.store(record{device: device{ID: id}, Address: d.Address}); err != nil {
			return err
		}
	}
	if m.host != nil {
		m.host.api.revoke(id)
	}
	if m.public != nil && m.public.api != nil {
		m.public.api.revoke(id)
	}
	if m.terminals != nil {
		m.terminals.RevokeTerminalDevice(id)
	}
	return nil
}

type pairedDevice struct {
	device
	Connected bool `json:"connected"`
}

type status struct {
	TerminalControl bool            `json:"terminal_control"`
	Enabled         bool            `json:"enabled"`
	Public          publicStatus    `json:"public"`
	Interface       string          `json:"interface"`
	Interfaces      []lan.Interface `json:"interfaces"`
	Devices         []pairedDevice  `json:"devices"`
	Pending         *device         `json:"pending,omitempty"`
	InvitationID    string          `json:"invitation_id,omitempty"`
	ExpiresAt       string          `json:"expires_at,omitempty"`
	Error           string          `json:"error,omitempty"`
}

func (m *Manager) status() status {
	links, err := m.network.interfaces()
	s := status{Enabled: m.monitor != nil, Interface: m.state.Interface, Interfaces: links, Devices: []pairedDevice{}}
	s.Public.Error = m.publicError
	s.Public.RestartPending = m.public == nil && m.state.Public != ""
	if p := m.public; p != nil {
		s.Public.Enabled = true
		s.Public.Epoch = p.grant.Epoch
		s.Public.Relay = p.grant.Relay
		s.Public.Direct = p.grant.Direct
		s.Public.Bootstrap = p.grant.Bootstrap
		s.Public.STUN = p.grant.STUN
	} else if s.Public.RestartPending {
		s.Public.Relay = m.state.RelayDigest != ""
	}
	s.TerminalControl = m.terminals != nil && m.terminals.RemoteTerminalControl()
	if s.Interfaces == nil {
		s.Interfaces = []lan.Interface{}
	}
	if m.problem == errNetwork && m.monitor != nil {
		s.Error = "局域网访问已暂停，正在等待原网络接口恢复"
	} else if m.problem != nil {
		s.Error = m.problem.Error()
	} else if err != nil {
		s.Error = errNetwork.Error()
	}
	connected := make(map[string]bool)
	if m.host != nil {
		m.host.api.connections(connected)
	}
	if m.public != nil && m.public.api != nil {
		m.public.api.connections(connected)
	}
	for _, d := range m.state.Devices {
		if d.Leaf != "" {
			s.Devices = append(s.Devices, pairedDevice{d.device, connected[d.ID]})
		}
	}
	slices.SortFunc(s.Devices, func(a, b pairedDevice) int { return cmp.Compare(a.ID, b.ID) })
	if inv := m.invite; inv != nil {
		s.InvitationID = inv.id
		s.ExpiresAt = inv.expires.Format(time.RFC3339)
		if inv.pending != nil {
			d := inv.pending.device
			s.Pending = &d
		}
	}
	return s
}

type command struct {
	Action       string `json:"action"`
	Bootstrap    string `json:"bootstrap,omitempty"`
	STUN         string `json:"stun,omitempty"`
	Relay        string `json:"relay,omitempty"`
	Epoch        string `json:"epoch,omitempty"`
	Acknowledge  bool   `json:"acknowledge,omitempty"`
	Interface    string `json:"interface,omitempty"`
	ID           string `json:"id,omitempty"`
	InvitationID string `json:"invitation_id,omitempty"`
}

func decodeCommand(w http.ResponseWriter, r *http.Request, c *command) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return errCommand
	}
	fields := map[string]any{
		"action": &c.Action, "bootstrap": &c.Bootstrap, "stun": &c.STUN,
		"relay": &c.Relay, "epoch": &c.Epoch, "acknowledge": &c.Acknowledge,
		"interface": &c.Interface, "id": &c.ID, "invitation_id": &c.InvitationID,
	}
	seen := make(map[string]bool)
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok || fields[name] == nil || seen[name] || dec.Decode(fields[name]) != nil {
			return errCommand
		}
		seen[name] = true
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return errCommand
	}
	if c.Action == "enable_auto" {
		for key := range seen {
			if key != "action" && key != "acknowledge" && key != "interface" {
				return errCommand
			}
		}
	}
	if c.Action == "allow_relay" || c.Action == "disable_relay" {
		if seen["bootstrap"] || seen["stun"] || seen["interface"] || seen["id"] || seen["invitation_id"] ||
			c.Action == "disable_relay" && (seen["acknowledge"] || seen["relay"]) {
			return errors.New("请单独设置或撤销自管中继")
		}
	} else if seen["relay"] || seen["epoch"] {
		return errors.New("请单独设置自管中继")
	}
	return nil
}

func (m *Manager) manage(c command) (any, error) {
	if m.problem == errState {
		return nil, errState
	}
	switch c.Action {
	case "enable":
		if err := m.enable(c.Interface); err != nil {
			return nil, err
		}
		m.problem = nil
		m.watch()
	case "disable":
		m.stop()
		m.problem = m.saveDisabled(true)
		return nil, m.problem
	case "enable_auto":
		return nil, m.enableAutomatic(c)
	case "enable_public":
		return nil, m.enablePublic(c)
	case "allow_relay", "disable_relay":
		return nil, m.changeRelay(c)
	case "disable_public":
		m.stopPublic()
		return nil, m.saveDisabled(false)
	case "allow_terminal", "deny_terminal":
		allow := c.Action == "allow_terminal"
		if m.terminals == nil || allow && m.host == nil {
			return nil, errors.New("请先在主机上开启局域网访问")
		}
		m.terminals.SetRemoteTerminalControl(allow)
	case "disconnect", "remove":
		return nil, m.disconnect(c.ID, c.Action == "remove")
	case "invite":
		return m.begin(rand.Text())
	case "approve", "approve_workspace", "reject", "cancel":
		return nil, m.decide(c)
	default:
		return nil, errors.New("不支持的设备操作")
	}
	return nil, nil
}

func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	var c command
	if r.Method == http.MethodPost {
		if err := decodeCommand(w, r, &c); err != nil {
			code := http.StatusConflict
			if err == errCommand {
				code = http.StatusBadRequest
			}
			failure(w, code, err.Error())
			return
		}
	}
	m.mu.Lock()
	var result any
	var err error
	switch {
	case m.closed:
		err = errors.New("设备管理已停止")
	case r.Method == http.MethodGet:
		result = m.status()
	case r.Method == http.MethodPost:
		result, err = m.manage(c)
	default:
		err = errors.New("不支持的设备操作")
	}
	m.mu.Unlock()
	if err != nil {
		failure(w, 409, err.Error())
	} else if result == nil {
		w.WriteHeader(http.StatusNoContent)
	} else {
		json.NewEncoder(w).Encode(result)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(new(any)) == io.EOF
}

func failure(w http.ResponseWriter, code int, message string) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "invalid", "message": message}})
}
