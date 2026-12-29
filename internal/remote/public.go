package remote

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"strconv"
	"time"

	"agentworkspace/internal/remote/mesh"
	"github.com/zalando/go-keyring"
)

const (
	publicService     = "ct0x.host.network"
	publicUnavailable = "公网访问暂不可用，正在重试"
)

type publicStatus struct {
	Direct         string `json:"direct,omitempty"`
	Enabled        bool   `json:"enabled"`
	RestartPending bool   `json:"restart_pending,omitempty"`
	Epoch          string `json:"epoch,omitempty"`
	Relay          bool   `json:"relay,omitempty"`
	Bootstrap      string `json:"bootstrap,omitempty"`
	STUN           string `json:"stun,omitempty"`
	Error          string `json:"error,omitempty"`
}

type publicAccess struct {
	grant   mesh.Grant
	ca      *authority
	api     *endpoint
	pending chan net.Listener
	cancel  context.CancelFunc
}

type directListener struct {
	net.Listener
	node *mesh.Node
}

func (ln *directListener) Close() error {
	return errors.Join(ln.Listener.Close(), ln.node.Close())
}

func listenDirect(ctx context.Context, g mesh.Grant) (net.Listener, error) {
	if g.Direct != "" {
		if err := mesh.Validate(g); err != nil {
			return nil, err
		}
		return (&net.ListenConfig{}).Listen(ctx, "tcp", g.Direct)
	}
	node, err := mesh.Open(ctx, g)
	if err != nil {
		return nil, err
	}
	ln, err := node.Listen()
	if err != nil {
		node.Close()
		return nil, err
	}
	return &directListener{ln, node}, nil
}

func (m *Manager) startPublic() {
	p := m.public
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	pending := make(chan net.Listener, 1)
	p.pending, p.cancel = pending, cancel
	go func() {
		ln, err := m.network.direct(ctx, p.grant)
		cancel()
		pending <- ln
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.public != p {
			return
		}
		p.pending, p.cancel = nil, nil
		if err != nil {
			m.publicError = publicUnavailable
			if p.grant.Direct != "" {
				m.publicError = "暂时无法监听公网地址，请检查所选接口，正在重试"
			}
			return
		}
		p.api = m.serve(ln, p.ca, nil)
		m.publicError = ""
	}()
}

func (m *Manager) stopPublic() {
	p := m.public
	m.public = nil
	m.publicError = ""
	if p == nil {
		return
	}
	if p.pending != nil {
		p.cancel()
		if ln := <-p.pending; ln != nil {
			ln.Close()
		}
	}
	if p.api != nil {
		p.api.stop(nil)
	}
}

func relayDigest(relay bool, data []byte) string {
	if relay {
		return digest(data)
	}
	return ""
}

func (m *Manager) restorePublic() {
	if m.state.Public == "" {
		return
	}
	var g mesh.Grant
	data, err := keyring.Get(publicService, digest(m.state.Root)+"."+m.state.Public)
	if err != nil || json.Unmarshal([]byte(data), &g) != nil || g.Epoch != m.state.Public ||
		relayDigest(g.Relay, []byte(data)) != m.state.RelayDigest || g.Address != mesh.HostIP || mesh.Validate(g) != nil {
		m.publicError = "无法恢复公网配置，请检查系统安全存储或取消自动开启后重新设置"
		return
	}
	var ca *authority
	if m.host != nil {
		ca = m.host.ca
	} else {
		ca, err = hostIdentity(m.state.Root)
		if err != nil {
			m.publicError = err.Error()
			return
		}
	}
	m.public = &publicAccess{grant: g, ca: ca}
	m.refreshPublic()
}

func (m *Manager) enablePublic(c command) error {
	if m.host == nil {
		return errors.New("请先开启局域网访问")
	}
	if m.state.RelayDigest != "" || m.public != nil && m.public.grant.Direct != "" {
		return errors.New("请先关闭公网访问，再重新设置引导节点")
	}
	if !c.Acknowledge {
		return errors.New("请先确认引导节点和打洞服务器可见的网络信息")
	}
	if err := mesh.ValidateEndpoint(c.Bootstrap, c.STUN); err != nil {
		return err
	}
	if p := m.public; p != nil && p.grant.Bootstrap == c.Bootstrap && p.grant.STUN == c.STUN {
		return nil
	}
	return m.installPublic(mesh.Grant{Bootstrap: c.Bootstrap, STUN: c.STUN})
}

func (m *Manager) changeRelay(c command) error {
	allow := c.Action == "allow_relay"
	p := m.public
	if p == nil || p.grant.Epoch != c.Epoch || p.grant.Direct != "" || p.grant.Relay == allow {
		return errors.New("公网设置已更改，请刷新后重新确认")
	}
	if allow {
		if m.host == nil {
			return errors.New("请先恢复局域网访问，再设置自管中继")
		}
		if !c.Acknowledge {
			return errors.New("请确认中继节点由你管理，并了解转发可见的网络信息及流量费用")
		}
		if mesh.ValidateEndpoint(c.Relay, "") != nil {
			return errors.New("请填写 tcp://公网IPv4:端口 格式的自管中继地址")
		}
	}
	m.stopPublic()
	if err := m.saveDisabled(false); err != nil || !allow {
		return err
	}
	return m.installPublic(mesh.Grant{Bootstrap: c.Relay, Relay: true})
}

func (m *Manager) installPublic(g mesh.Grant) error {
	g.Epoch, g.Name, g.Secret = rand.Text(), rand.Text(), rand.Text()
	g.Address = mesh.HostIP
	data, err := json.Marshal(g)
	prefix := digest(m.state.Root) + "."
	if err != nil || keyring.Set(publicService, prefix+g.Epoch, string(data)) != nil {
		return errors.New("无法将公网配置保存到系统安全存储")
	}
	old := m.state.Public
	next := m.state
	next.Public = g.Epoch
	next.RelayDigest = relayDigest(g.Relay, data)
	next.Devices = maps.Clone(next.Devices)
	for id, d := range next.Devices {
		if d.Leaf == "" {
			d.Address = 0
		}
		d.PublicEpoch = ""
		next.Devices[id] = d
	}
	if err := m.save(next); err != nil {
		keyring.Delete(publicService, prefix+g.Epoch)
		return err
	}
	m.stopPublic()
	if old != "" {
		keyring.Delete(publicService, prefix+old)
	}
	m.public = &publicAccess{grant: g, ca: m.host.ca}
	m.startPublic()
	return nil
}

func (m *Manager) saveDisabled(all bool) error {
	next := m.state
	if all {
		next.Interface = ""
	}
	if next.Public == "" && next.RelayDigest == "" && next.Interface == m.state.Interface {
		return nil
	}
	next.RelayDigest = ""
	var err error
	if next.Public != "" {
		err = keyring.Delete(publicService, digest(next.Root)+"."+next.Public)
		next.Public = ""
	}
	if m.save(next) != nil {
		if m.state.Public != "" {
			m.publicError = "公网访问已暂停，关闭设置未保存，重启前请再次关闭"
		}
		if all {
			return errors.New("远程访问已暂停，关闭设置未保存，重启前请再次关闭")
		}
		return errors.New(m.publicError)
	}
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		m.publicError = "已关闭公网访问，但无法清除系统安全存储中的旧配置"
		return errors.New(m.publicError)
	}
	return nil
}

func (m *Manager) deviceGrant(d record) (mesh.Grant, error) {
	if m.public == nil {
		return mesh.Grant{}, nil
	}
	g := m.public.grant
	if g.Direct != "" && m.public.api == nil {
		return mesh.Grant{}, errors.New("自动直连暂不可用")
	}
	next := d
	if d.Address == 0 {
		var used [256]bool
		for _, item := range m.state.Devices {
			used[item.Address] = true
		}
		for i := 2; i <= 254; i++ {
			if !used[i] {
				next.Address = uint8(i)
				break
			}
		}
		if next.Address == 0 {
			return mesh.Grant{}, errors.New("公网设备地址已用完，请移除旧设备并重新设置公网访问")
		}
	}
	if g.Relay || g.Direct != "" {
		next.PublicEpoch = g.Epoch
	}
	if next != d {
		if err := m.store(next); err != nil {
			return mesh.Grant{}, err
		}
	}
	g.Address = "10.134.56." + strconv.Itoa(int(next.Address))
	return g, nil
}

func (m *Manager) probe(r *http.Request, local bool, d record) (any, error) {
	if r.Method != http.MethodGet || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, nil
	}
	for header := range r.Header {
		switch header {
		case "Accept", "Accept-Encoding", "User-Agent", "Connection":
		default:
			return nil, nil
		}
	}
	switch r.RequestURI {
	case "/_ct0x/path":
		result := struct {
			Path  string `json:"path"`
			Epoch string `json:"epoch"`
			Relay bool   `json:"relay,omitempty"`
		}{Path: "lan"}
		if !local {
			result.Path = "direct"
		}
		if m.public != nil {
			result.Epoch = m.public.grant.Epoch
			result.Relay = m.public.grant.Relay
		}
		return result, nil
	case "/_ct0x/network":
		if local {
			return m.deviceGrant(d)
		}
	}
	return nil, nil
}

func writeProbe(w http.ResponseWriter, result any, err error) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case err != nil:
		failure(w, http.StatusServiceUnavailable, err.Error())
	case result == nil:
		failure(w, http.StatusForbidden, "设备请求无效")
	default:
		json.NewEncoder(w).Encode(result)
	}
}
