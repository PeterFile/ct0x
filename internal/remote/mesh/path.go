package mesh

import (
	"context"
	"encoding/binary"
	"net/netip"

	et "github.com/easytier/easytier/easytier-go"
	"github.com/easytier/easytier/easytier-go/platform"
)

type path struct {
	target uint32
	link   *wire
}

func (n *Node) resolve(ctx context.Context, peer uint32) path {
	routes, err := n.instance.ListRoute(ctx)
	if err != nil {
		return path{}
	}
	route := endpointRoute(routes, n.server, peer)
	if route == nil {
		return path{}
	}
	target, next := route.GetPeerId(), route.GetNextHopPeerId()
	if target != next && n.network.relay == nil {
		return path{}
	}
	peers, err := n.instance.ListPeer(ctx)
	if err != nil || ctx.Err() != nil || n.closed.Load() {
		return path{}
	}
	for _, p := range peers {
		if p.GetPeerId() != next {
			continue
		}
		for _, c := range p.GetConns() {
			if !c.GetIsClosed() && c.GetPeerId() == next {
				if link := n.network.connected(c.GetMyPeerId(), target, next); link != nil {
					return path{target, link}
				}
			}
		}
	}
	return path{}
}

func endpointRoute(routes []*et.Route, server bool, peer uint32) *et.Route {
	ip := netip.MustParseAddr(HostIP).As4()
	host := binary.BigEndian.Uint32(ip[:])
	var target *et.Route
	for _, r := range routes {
		addr := r.GetIpv4Addr().GetAddress().GetAddr()
		if server && r.GetPeerId() != peer || !server && addr != host {
			continue
		}
		if target != nil || r.GetPeerId() == 0 || r.GetFeatureFlag().GetIsPublicServer() {
			return nil
		}
		if server && (addr <= host || addr >= host+254) || peer != 0 && r.GetPeerId() != peer {
			return nil
		}
		target = r
	}
	if target == nil || target.GetNextHopPeerId() == 0 {
		return nil
	}
	next := target.GetNextHopPeerId()
	direct := next == target.GetPeerId()
	if direct && target.GetCost() != 1 || !direct && target.GetCost() != 2 {
		return nil
	}
	var relay *et.Route
	for _, r := range routes {
		if r == target {
			continue
		}
		if r.GetPeerId() == target.GetPeerId() || r.GetIpv4Addr().GetAddress().GetAddr() == target.GetIpv4Addr().GetAddress().GetAddr() {
			return nil
		}
		if r.GetPeerId() == next {
			flags := r.GetFeatureFlag()
			if relay != nil || r.GetCost() != 1 || r.GetNextHopPeerId() != next || !flags.GetIsPublicServer() || flags.GetDisableRelayData() || flags.GetAvoidRelayData() {
				return nil
			}
			relay = r
		}
	}
	if !direct && relay == nil {
		return nil
	}
	return target
}

func (nw *network) connected(local, target, next uint32) *wire {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	if local == 0 || local == target || local == next {
		return nil
	}
	for c := range nw.live {
		if c.local != local || c.peer != target {
			continue
		}
		if next != target || c.purpose != platform.TCPConnectDirect && c.purpose != platform.TCPConnectHolePunch {
			return nil
		}
		return c
	}
	if next != target && nw.manual != nil && nw.manual.local == local && nw.manual.peer == next {
		if _, ok := nw.live[nw.manual]; ok {
			return nw.manual
		}
	}
	return nil
}
