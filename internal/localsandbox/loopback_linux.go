package localsandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const loopbackSocketPath = "/.agent-workspace/relay.sock"

type loopbackPlan struct {
	Device, Inode uint64
	Port          uint16
	EnvFile       string
}

func preparePrivateLoopback(relay PrivateLoopback, private string, protected []string) (*loopbackPlan, error) {
	path, err := filepath.EvalSymlinks(relay.Socket)
	if err != nil || path != relay.Socket || !filepath.IsAbs(path) || relay.Port == 0 {
		return nil, ErrUnavailable
	}
	if filepath.Dir(relay.EnvFile) != private {
		return nil, ErrUnavailable
	}
	if err := exclude(path, protected); err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("私有回环代理要求当前用户独占的 Unix 套接字")
	}
	return &loopbackPlan{Device: uint64(st.Dev), Inode: st.Ino, Port: relay.Port, EnvFile: relay.EnvFile}, nil
}

func privateLoopbackEnv(plan loopbackPlan) ([]string, error) {
	data, err := os.ReadFile(plan.EnvFile)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(plan.EnvFile); err != nil {
		return nil, err
	}
	var env []string
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	return env, nil
}

type privateLoopbackServer struct {
	http      *http.Server
	transport *http.Transport
	done      chan struct{}
}

func startPrivateLoopback(plan loopbackPlan) (*privateLoopbackServer, error) {
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		return nil, fmt.Errorf("私有回环未获得隔离网络命名空间")
	}
	var st unix.Stat_t
	if err := unix.Lstat(loopbackSocketPath, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || uint64(st.Dev) != plan.Device || st.Ino != plan.Inode {
		return nil, ErrUnavailable
	}
	address := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), plan.Port)
	listener, err := net.Listen("tcp4", address.String())
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", loopbackSocketPath)
		},
		DisableCompression: true, MaxConnsPerHost: 4, MaxResponseHeaderBytes: 32 << 10,
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(&url.URL{Scheme: "http", Host: "private-relay"})
		},
		Transport: transport,
	}
	server := &privateLoopbackServer{
		http: &http.Server{Handler: proxy, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second,
			WriteTimeout: time.Minute, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 32 << 10},
		transport: transport, done: make(chan struct{}),
	}
	go func() {
		defer close(server.done)
		_ = server.http.Serve(listener)
	}()
	return server, nil
}

func (server *privateLoopbackServer) close() {
	_ = server.http.Close()
	server.transport.CloseIdleConnections()
	<-server.done
}
