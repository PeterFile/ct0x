package provider

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDarwinPublicEgressValidatesAnswersBeforeDial(t *testing.T) {
	ctx := context.Background()
	public := netip.MustParseAddr("151.101.0.223")
	local := netip.MustParseAddr("151.101.3.1")
	loopback := netip.MustParseAddr("127.0.0.1")
	publicIPv6 := netip.MustParseAddr("2606:4700::1111")
	var resolved []string
	var dialed []netip.AddrPort
	dial := darwinPublicEgressDial{
		resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			resolved = append(resolved, host)
			switch host {
			case "mixed.example.":
				return []netip.Addr{public, loopback}, nil
			case "local.example.":
				return []netip.Addr{public, local}, nil
			case "changing.example.":
				if len(resolved) == 3 {
					return []netip.Addr{publicIPv6, public}, nil
				}
				return []netip.Addr{loopback}, nil
			default:
				t.Fatalf("unexpected resolution %s", host)
				return nil, domain.Forbidden
			}
		},
		route: func(_ context.Context, address netip.Addr) error {
			if address == public {
				return nil
			}
			if address == publicIPv6 {
				return domain.Unavailable
			}
			return domain.Forbidden
		},
		connect: func(_ context.Context, address netip.AddrPort) (net.Conn, error) {
			dialed = append(dialed, address)
			left, right := net.Pipe()
			right.Close()
			return left, nil
		},
	}
	for _, target := range []string{
		"localhost:443", "app.localhost:443", "123.45:443", "127.0.0.1:443", "10.1.2.3:443",
		"100.64.1.1:443", "169.254.169.254:443", "[fe80::1%lo0]:443", "[::ffff:151.101.0.223]:443",
		"[64:ff9b::a00:1]:443", "[2002:a00:1::1]:443", "mixed.example:443", "local.example:443",
	} {
		if conn, err := dial.tunnel(ctx, "tcp", target); conn != nil || !errors.Is(err, domain.Forbidden) {
			t.Fatalf("target %q: connection=%v, error=%v", target, conn, err)
		}
	}
	if len(dialed) != 0 {
		t.Fatalf("denied destination was dialed: %v", dialed)
	}
	accepted, err := dial.tunnel(ctx, "tcp", "Changing.Example:443")
	if err != nil {
		t.Fatal(err)
	}
	accepted.Close()
	if conn, err := dial.tunnel(ctx, "tcp", "changing.example:443"); conn != nil || !errors.Is(err, domain.Forbidden) {
		t.Fatalf("rebound target: connection=%v, error=%v", conn, err)
	}
	if !slices.Equal(dialed, []netip.AddrPort{netip.AddrPortFrom(public, 443)}) ||
		!slices.Equal(resolved, []string{"mixed.example.", "local.example.", "changing.example.", "changing.example."}) {
		t.Fatalf("dialed=%v, resolved=%v", dialed, resolved)
	}
}

func TestDarwinPublicEgressRouteRequiresGateway(t *testing.T) {
	public := "    route to: 151.101.0.223\n  gateway: 192.168.1.1\n  interface: en0\n  flags: <UP,GATEWAY,DONE>\n"
	route, err := parseDarwinEgressRoute(public)
	if err != nil || route.iface != "en0" || route.gateway != "192.168.1.1" {
		t.Fatalf("default gateway route: %+v, %v", route, err)
	}
	for _, output := range []string{
		"flags: <UP,DONE>\ninterface: en0\ngateway: 192.168.1.1\n",
		"flags: <UP,GATEWAY,LOCAL>\ninterface: lo0\ngateway: 127.0.0.1\n",
		"flags: <UP,GATEWAY,BLACKHOLE>\ninterface: en0\ngateway: 192.168.1.1\n",
		"flags: <UP,GATEWAY>\ninterface: en0\ngateway: link#9\n",
	} {
		if route, err := parseDarwinEgressRoute(output); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("non-external route admitted: %+v, %v", route, err)
		}
	}
}
