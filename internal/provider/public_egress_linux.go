//go:build linux

package provider

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

type linuxPublicEgressDial struct {
	resolve func(context.Context, string) ([]netip.Addr, error)
	connect func(context.Context, netip.AddrPort) (net.Conn, error)
}

func defaultLinuxPublicEgressDial() linuxPublicEgressDial {
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return linuxPublicEgressDial{
		resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return resolver.LookupNetIP(ctx, "ip", host)
		},
		connect: func(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
			network := "tcp4"
			if address.Addr().Is6() {
				network = "tcp6"
			}
			return dialer.DialContext(ctx, network, address.String())
		},
	}
}

func (dial linuxPublicEgressDial) tunnel(ctx context.Context, _, destination string) (net.Conn, error) {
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
		if contained, err := hostInterfaceContains(address); err != nil || contained {
			return nil, domain.Forbidden
		}
	}
	for _, address := range addresses {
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

func startLinuxPublicEgress(ctx context.Context, egressDir string, dial linuxPublicEgressDial) (*nativeModelEgress, string, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", "", err
	}
	if err := os.Mkdir(egressDir, 0700); err != nil {
		return nil, "", "", err
	}
	cert, ca, err := nativeControlTLS()
	if err != nil {
		return nil, "", "", err
	}
	caPath := filepath.Join(egressDir, "public-egress-ca.pem")
	if err := os.WriteFile(caPath, ca, 0400); err != nil {
		return nil, "", "", err
	}
	sockDir := filepath.Join(egressDir, "sock")
	if err := os.Mkdir(sockDir, 0700); err != nil {
		return nil, "", "", err
	}
	socketPath := filepath.Join(sockDir, "egress.sock")
	unixListener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		return nil, "", "", err
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		return nil, "", "", errors.Join(err, unixListener.Close())
	}
	tlsListener := tls.NewListener(unixListener, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	egress := nativeEgressOnListener(context.WithoutCancel(ctx), tlsListener, socketPath, nativeModelTunnelAddress,
		func(_ context.Context, network, destination string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return dial.tunnel(ctx, network, destination)
		}, false)
	context.AfterFunc(ctx, egress.quiesce)
	return egress, socketPath, caPath, nil
}

func prepareLinuxWorkerPublicEgress(ctx context.Context, egressDir, workerHome string, port uint16, dial *linuxPublicEgressDial) (*nativeModelEgress, *localsandbox.PrivateLoopback, error) {
	selected := defaultLinuxPublicEgressDial()
	if dial != nil {
		selected = *dial
	}
	egress, socketPath, caPath, err := startLinuxPublicEgress(ctx, egressDir, selected)
	if err != nil {
		return nil, nil, err
	}
	const sandboxCAPath = "/.agent-workspace/public-egress-ca.pem"
	curlConfig := filepath.Join(workerHome, ".curlrc")
	if err := os.WriteFile(curlConfig, fmt.Appendf(nil, "proxy-cacert = %q\n", sandboxCAPath), 0400); err != nil {
		return nil, nil, errors.Join(err, egress.Close())
	}
	proxy := "https://127.0.0.1:" + strconv.Itoa(int(port))
	envBytes, err := json.Marshal(publicEgressEnv(proxy, sandboxCAPath))
	if err != nil {
		return nil, nil, errors.Join(err, egress.Close())
	}
	envFile := filepath.Join(workerHome, "public-egress-env.json")
	if err := os.WriteFile(envFile, envBytes, 0400); err != nil {
		return nil, nil, errors.Join(err, egress.Close())
	}
	return egress, &localsandbox.PrivateLoopback{
		Socket:  socketPath,
		Port:    port,
		EnvFile: envFile,
		Tunnel:  true,
		CAFile:  caPath,
	}, nil
}
