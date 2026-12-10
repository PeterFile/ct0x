package localsandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	loopbackSocketPath = "/.agent-workspace/relay.sock"
	loopbackCAPath     = "/.agent-workspace/public-egress-ca.pem"
)

type loopbackPlan struct {
	Device, Inode uint64
	Port          uint16
	EnvFile       string
	Tunnel        bool
	CA            *bindRoot
	InheritedFDs  int
}

func preparePrivateLoopback(relay PrivateLoopback, private string, protected []string) (*loopbackPlan, error) {
	path, err := filepath.EvalSymlinks(relay.Socket)
	if err != nil || path != relay.Socket || !filepath.IsAbs(path) || relay.Port == 0 || relay.InheritedFDs < 0 {
		return nil, ErrUnavailable
	}
	if relay.EnvFile != "" && filepath.Dir(relay.EnvFile) != private {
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
	plan := &loopbackPlan{Device: uint64(st.Dev), Inode: st.Ino, Port: relay.Port, EnvFile: relay.EnvFile, Tunnel: relay.Tunnel, InheritedFDs: relay.InheritedFDs}
	if relay.CAFile != "" {
		if !filepath.IsAbs(relay.CAFile) || filepath.Clean(relay.CAFile) != relay.CAFile {
			return nil, ErrUnavailable
		}
		caPath, err := filepath.EvalSymlinks(relay.CAFile)
		if err != nil || caPath != relay.CAFile {
			return nil, ErrUnavailable
		}
		if err := exclude(caPath, protected); err != nil {
			return nil, err
		}
		var caStat unix.Stat_t
		if err := unix.Lstat(caPath, &caStat); err != nil {
			return nil, err
		}
		if caStat.Mode&unix.S_IFMT != unix.S_IFREG || caStat.Mode&0077 != 0 || caStat.Uid != uint32(os.Geteuid()) {
			return nil, ErrUnavailable
		}
		plan.CA = &bindRoot{Path: caPath, Device: uint64(caStat.Dev), Inode: caStat.Ino}
	}
	return plan, nil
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
	listener  net.Listener
	http      *http.Server
	transport *http.Transport
	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
	wg        sync.WaitGroup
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
	if plan.CA != nil {
		ca := bindRoot{Path: loopbackCAPath, Device: plan.CA.Device, Inode: plan.CA.Inode}
		if err := ca.checkReadOnly(false); err != nil {
			return nil, err
		}
	}
	address := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), plan.Port)
	listener, err := net.Listen("tcp4", address.String())
	if err != nil {
		return nil, err
	}
	if plan.Tunnel {
		server := &privateLoopbackServer{
			listener: listener,
			conns:    make(map[net.Conn]struct{}),
			done:     make(chan struct{}),
		}
		go server.serveTunnel()
		return server, nil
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

func (server *privateLoopbackServer) serveTunnel() {
	defer close(server.done)
	for {
		client, err := server.listener.Accept()
		if err != nil {
			return
		}
		server.mu.Lock()
		if server.closed {
			server.mu.Unlock()
			_ = client.Close()
			continue
		}
		server.conns[client] = struct{}{}
		server.wg.Add(1)
		server.mu.Unlock()
		go server.relayTunnel(client)
	}
}

func (server *privateLoopbackServer) relayTunnel(client net.Conn) {
	defer func() {
		_ = client.Close()
		server.mu.Lock()
		delete(server.conns, client)
		server.mu.Unlock()
		server.wg.Done()
	}()
	upstream, err := (&net.Dialer{Timeout: 2 * time.Second}).Dial("unix", loopbackSocketPath)
	if err != nil {
		return
	}
	server.mu.Lock()
	if server.closed {
		server.mu.Unlock()
		_ = upstream.Close()
		return
	}
	server.conns[upstream] = struct{}{}
	server.mu.Unlock()
	defer func() {
		_ = upstream.Close()
		server.mu.Lock()
		delete(server.conns, upstream)
		server.mu.Unlock()
	}()
	outgoing := make(chan struct{})
	go func() {
		defer close(outgoing)
		copyPrivateTunnelHalf(upstream, client)
	}()
	copyPrivateTunnelHalf(client, upstream)
	<-outgoing
}

func copyPrivateTunnelHalf(dst, src net.Conn) {
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = src.Close()
		return
	}
	if half, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	} else {
		_ = dst.Close()
	}
}

func (server *privateLoopbackServer) close() {
	if server.http != nil {
		_ = server.http.Close()
		server.transport.CloseIdleConnections()
		<-server.done
		return
	}
	server.mu.Lock()
	server.closed = true
	_ = server.listener.Close()
	for conn := range server.conns {
		_ = conn.Close()
	}
	server.mu.Unlock()
	<-server.done
	server.wg.Wait()
}
