package remote

import (
	"errors"
	"net"
	"net/netip"

	"agentworkspace/internal/remote/lan"
	"agentworkspace/internal/remote/mesh"
)

var noDirectAddress = errors.New("所选接口没有可用的公网 IPv6 或 IPv4 地址，请检查网络或改用引导节点")

func interfaceAddresses(link lan.Interface) []netip.Addr {
	nic, err := net.InterfaceByName(link.Name)
	if err != nil || nic.Flags&net.FlagUp == 0 || nic.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
		return nil
	}
	addrs, err := nic.Addrs()
	if err != nil {
		return nil
	}
	var result []netip.Addr
	found := false
	for _, addr := range addrs {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil {
			continue
		}
		ip := prefix.Addr()
		if ip.String() == link.Address {
			found = true
		}
		result = append(result, ip)
	}
	if !found {
		return nil
	}
	return result
}

func (m *Manager) automaticAddress(previous string) string {
	if m.host == nil || m.state.Port < 1024 || m.network.addresses == nil {
		return ""
	}
	var selected netip.Addr
	for _, ip := range m.network.addresses(m.host.iface) {
		if !mesh.PublicAddress(ip) {
			continue
		}
		if previous == netip.AddrPortFrom(ip, m.state.Port).String() {
			return previous
		}
		if !selected.IsValid() || selected.Is4() && ip.Is6() {
			selected = ip
		}
	}
	if !selected.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(selected, m.state.Port).String()
}

func (m *Manager) enableAutomatic(c command) error {
	if m.host == nil {
		return errors.New("请先开启局域网访问")
	}
	if c.Interface == "" || c.Interface != m.host.iface.Name {
		return errors.New("网络接口已更改，请刷新后重新确认")
	}
	if !c.Acknowledge {
		return errors.New("请先确认在所选接口开放公网直连端口")
	}
	if m.public != nil && m.public.grant.Direct != "" {
		return nil
	}
	if m.state.Public != "" {
		return errors.New("请先关闭现有公网连接，再启用自动直连")
	}
	address := m.automaticAddress("")
	if address == "" {
		return noDirectAddress
	}
	return m.installPublic(mesh.Grant{Direct: address})
}

func (m *Manager) refreshPublic() {
	p := m.public
	if p == nil {
		return
	}
	if p.grant.Direct != "" {
		address := m.automaticAddress(p.grant.Direct)
		if address != p.grant.Direct {
			if p.api != nil || p.pending != nil {
				m.stopPublic()
				m.public = &publicAccess{grant: p.grant, ca: p.ca}
			}
			if address == "" {
				m.publicError = noDirectAddress.Error()
			} else if err := m.installPublic(mesh.Grant{Direct: address}); err != nil {
				m.publicError = err.Error()
			}
			return
		}
	}
	if p.api == nil && p.pending == nil {
		m.startPublic()
	}
}
