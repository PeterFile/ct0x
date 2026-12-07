package provider

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

type darwinPublicEgressDial struct {
	resolve func(context.Context, string) ([]netip.Addr, error)
	route   func(context.Context, netip.Addr) error
	connect func(context.Context, netip.AddrPort) (net.Conn, error)
}

func startDarwinPublicEgress(ctx context.Context, caPath string, dial darwinPublicEgressDial) (*nativeModelEgress, error) {
	listener, err := newDarwinTLSLoopback(ctx, caPath, nil)
	if err != nil {
		return nil, err
	}
	egress := nativeEgressOnListener(context.WithoutCancel(ctx), listener, "", nativeModelTunnelAddress,
		func(_ context.Context, network, destination string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return dial.tunnel(ctx, network, destination)
		}, false)
	context.AfterFunc(ctx, egress.quiesce)
	return egress, nil
}

func defaultDarwinPublicEgressDial() darwinPublicEgressDial {
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	return darwinPublicEgressDial{
		resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return resolver.LookupNetIP(ctx, "ip", host)
		},
		route: func(ctx context.Context, address netip.Addr) error {
			_, err := darwinPublicInterface(ctx, address)
			return err
		},
		connect: func(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
			iface, err := darwinPublicInterface(ctx, address.Addr())
			if err != nil {
				return nil, err
			}
			network, level, option := "tcp4", unix.IPPROTO_IP, unix.IP_BOUND_IF
			if address.Addr().Is6() {
				network, level, option = "tcp6", unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
			}
			dialer := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
				var socketErr error
				err := raw.Control(func(fd uintptr) {
					socketErr = unix.SetsockoptInt(int(fd), level, option, iface.Index)
				})
				return errors.Join(err, socketErr)
			}}
			return dialer.DialContext(ctx, network, address.String())
		},
	}
}

func (dial darwinPublicEgressDial) tunnel(ctx context.Context, _, destination string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(destination)
	if err != nil || port != "443" {
		return nil, domain.Forbidden
	}
	var addresses []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{literal}
	} else {
		name, ok := publicEgressDNSName(host)
		if !ok {
			return nil, domain.Forbidden
		}
		addresses, err = dial.resolve(ctx, name)
		if err != nil {
			return nil, err
		}
	}
	if len(addresses) == 0 || len(addresses) > 32 {
		return nil, domain.Forbidden
	}
	for _, address := range addresses {
		if !publicEgressAddress(address) {
			return nil, domain.Forbidden
		}
	}
	verified := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		if err := dial.route(ctx, address); err != nil {
			if errors.Is(err, domain.Unavailable) {
				continue
			}
			return nil, err
		}
		verified = append(verified, address)
	}
	for _, address := range verified {
		conn, err := dial.connect(ctx, netip.AddrPortFrom(address, 443))
		if err == nil {
			return conn, nil
		}
		if errors.Is(err, domain.Forbidden) {
			return nil, err
		}
	}
	return nil, domain.Unavailable
}

type darwinEgressRoute struct {
	iface   string
	gateway string
}

func darwinPublicInterface(ctx context.Context, address netip.Addr) (*net.Interface, error) {
	if contained, err := hostInterfaceContains(address); err != nil || contained {
		return nil, domain.Forbidden
	}
	family := "-inet"
	if address.Is6() {
		family = "-inet6"
	}
	selected, err := darwinLookupEgressRoute(ctx, family, address.String())
	if err != nil {
		return nil, err
	}
	baseline, err := darwinLookupEgressRoute(ctx, family, "default")
	if err != nil {
		return nil, err
	}
	if selected != baseline {
		return nil, domain.Forbidden
	}
	iface, err := net.InterfaceByName(selected.iface)
	if err != nil || iface.Flags&net.FlagUp == 0 ||
		iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || len(iface.HardwareAddr) == 0 {
		return nil, domain.Forbidden
	}
	return iface, nil
}

func darwinLookupEgressRoute(ctx context.Context, family, target string) (darwinEgressRoute, error) {
	cmd := exec.CommandContext(ctx, "/sbin/route", "-n", "get", family, target)
	cmd.Env = []string{"LC_ALL=C"}
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return darwinEgressRoute{}, ctx.Err()
		}
		return darwinEgressRoute{}, domain.Unavailable
	}
	return parseDarwinEgressRoute(string(output))
}

func parseDarwinEgressRoute(output string) (darwinEgressRoute, error) {
	var result darwinEgressRoute
	var gatewayRoute bool
	for line := range strings.SplitSeq(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		value = strings.TrimSpace(value)
		switch key {
		case "gateway":
			gateway, err := netip.ParseAddr(value)
			if err != nil || gateway.IsLoopback() || gateway.IsUnspecified() {
				return darwinEgressRoute{}, domain.Forbidden
			}
			result.gateway = gateway.String()
		case "interface":
			result.iface = value
		case "flags":
			flags := strings.Split(strings.Trim(value, "<>"), ",")
			for _, flag := range flags {
				switch flag {
				case "GATEWAY":
					gatewayRoute = true
				case "REJECT", "BLACKHOLE", "LOCAL":
					return darwinEgressRoute{}, domain.Forbidden
				}
			}
		}
	}
	if !gatewayRoute || result.iface == "" || result.gateway == "" {
		return darwinEgressRoute{}, domain.Forbidden
	}
	return result, nil
}
