package main

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const fixtureAuthority = "models.fixture.invalid:443"
const gatePath = "/probe/ipc/gate.sock"

type observation struct {
	Authority string `json:"authority"`
	Accepted  bool   `json:"accepted"`
}

type capture struct {
	guard     sync.Mutex
	decisions []observation
	methods   []string
}

func main() {
	var err error
	switch {
	case len(os.Args) == 4 && os.Args[1] == "proxy":
		err = proxy(os.Args[2], os.Args[3])
	case len(os.Args) == 4 && os.Args[1] == "host":
		err = host(os.Args[2], os.Args[3])
	default:
		err = errors.New("expected host STAGE SOURCES or proxy CERT KEY")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func proxy(certFile, keyFile string) error {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return err
	}
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		return err
	}
	defer listener.Close()
	fmt.Println(listener.Addr().(*net.TCPAddr).Port)
	for {
		client, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer client.Close()
			_ = client.SetDeadline(time.Now().Add(20 * time.Second))
			peer, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: gatePath, Net: "unix"})
			if err != nil {
				return
			}
			defer peer.Close()
			go func() {
				_, _ = io.Copy(peer, client)
				_ = peer.CloseWrite()
			}()
			_, _ = io.Copy(client, peer)
		}()
	}
}

func (c *capture) connect(server http.ResponseWriter, request *http.Request, fixtureAddress *net.TCPAddr) {
	allowed := (request.Method == http.MethodConnect && request.RequestURI == fixtureAuthority &&
		request.Host == fixtureAuthority && request.URL.Host == fixtureAuthority &&
		request.URL.Scheme == "" && request.URL.User == nil && request.URL.Path == "" &&
		request.URL.RawQuery == "" && request.ContentLength == 0 && len(request.TransferEncoding) == 0)
	c.guard.Lock()
	c.decisions = append(c.decisions, observation{request.RequestURI, allowed})
	c.guard.Unlock()
	if !allowed {
		http.Error(server, "destination denied", http.StatusForbidden)
		return
	}
	backend, err := net.DialTimeout("tcp4", fixtureAddress.String(), 2*time.Second)
	if err != nil {
		http.Error(server, "fixture unreachable", http.StatusBadGateway)
		return
	}
	defer backend.Close()
	client, buffers, err := server.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(20 * time.Second))
	_ = backend.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := buffers.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffers.Flush(); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(backend, buffers.Reader)
		_ = backend.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(client, backend)
}

func (c *capture) model(server http.ResponseWriter, req *http.Request) {
	c.guard.Lock()
	c.methods = append(c.methods, req.Method+" "+req.URL.Path)
	c.guard.Unlock()
	if req.Header.Get("Authorization") != "Bearer "+syntheticAccess() {
		http.Error(server, "fixture authorization missing", http.StatusUnauthorized)
		return
	}
	if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/accounts/check") {
		server.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(server, `{"accounts":[{"id":"fixture-account","name":"Fixture","workspace_backend_origin":"NO_CONSTRAINT","account_routing_override":"NO_CONSTRAINT"}]}`)
		return
	}
	if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/config/bundle") {
		server.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(server, "{}")
		return
	}
	if req.Method != http.MethodPost || req.URL.Path != "/v1/responses" {
		http.NotFound(server, req)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(server, req.Body, 1<<20))
	if err != nil {
		http.Error(server, "fixture body rejected", http.StatusBadRequest)
		return
	}
	if strings.Contains(string(data), "fixture-trigger-401") {
		server.Header().Set("Content-Type", "application/json")
		server.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(server, `{"error":{"message":"fixture unauthorized","type":"invalid_request_error","code":"invalid_api_key"}}`)
		return
	}
	server.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(server, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture-response\"}}\n\n"+
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"id\":\"fixture-message\",\"content\":[{\"type\":\"output_text\",\"text\":\"fixture text across private TLS egress\"}]}}\n\n"+
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture-response\",\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"total_tokens\":0}}}\n\n")
}

var fixtureBearer string

func syntheticAccess() string { return fixtureBearer }

func save(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func namespace(stage, sources, role string, args []string) *exec.Cmd {
	command := []string{
		"--unshare-user", "--unshare-ipc", "--unshare-pid", "--unshare-uts", "--unshare-net",
		"--die-with-parent", "--new-session", "--disable-userns", "--clearenv",
		"--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LC_ALL", "C",
		"--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--dir", "/etc",
		"--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--ro-bind", filepath.Join(sources, "probe.py"), "/probe/probe.py",
	}
	if role == "control" {
		command = append(command,
			"--setenv", "HOME", "/probe/fixture/control", "--setenv", "TMPDIR", "/probe/fixture/control/tmp",
			"--ro-bind", filepath.Join(stage, "passwd"), "/etc/passwd",
			"--ro-bind", filepath.Join(stage, "group"), "/etc/group",
			"--ro-bind", filepath.Join(stage, "nsswitch.conf"), "/etc/nsswitch.conf",
			"--ro-bind", filepath.Join(stage, "codex"), "/opt/codex",
			"--ro-bind", filepath.Join(stage, "scope"), "/probe/scope",
			"--ro-bind", filepath.Join(stage, "egress"), "/probe/egress",
			"--ro-bind", filepath.Join(stage, "relay"), "/probe/ipc",
			"--bind", filepath.Join(stage, "fixture"), "/probe/fixture",
			"--ro-bind", filepath.Join(stage, "fixture/synthetic-host/auth.json"), "/probe/fixture/control/profile/auth.json")
	}
	command = append(command, "--chdir", "/", "--", "/usr/bin/python3", "-I", "/probe/probe.py", role)
	command = append(command, args...)
	cmd := exec.Command("/usr/bin/bwrap", command...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd
}

func host(stage, sources string) (result error) {
	cap := &capture{}
	receipt := map[string]any{}
	fixture := filepath.Join(stage, "fixture")
	defer func() {
		cap.guard.Lock()
		defer cap.guard.Unlock()
		receipt["connects"] = cap.decisions
		receipt["model_paths"] = cap.methods
		if result != nil {
			receipt["error"] = result.Error()
		}
		if err := save(filepath.Join(fixture, "egress.json"), receipt); err != nil {
			result = errors.Join(result, err)
		}
	}()
	bearer, err := os.ReadFile(filepath.Join(stage, "fixture-access"))
	if err != nil {
		return err
	}
	fixtureBearer = strings.TrimSpace(string(bearer))
	if !strings.HasSuffix(fixtureBearer, ".Zml4dHVyZQ") {
		return errors.New("fixture access token not recognized")
	}

	target, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer target.Close()
	address := target.Addr().(*net.TCPAddr)
	endpoint := &http.Server{Handler: http.HandlerFunc(cap.model), ReadHeaderTimeout: 2 * time.Second}
	defer endpoint.Close()
	go func() {
		_ = endpoint.ServeTLS(target, filepath.Join(stage, "model.pem"), filepath.Join(stage, "model.key"))
	}()

	unix, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(stage, "relay/gate.sock"), Net: "unix"})
	if err != nil {
		return err
	}
	defer unix.Close()
	if err := os.Chmod(unix.Addr().String(), 0600); err != nil {
		return err
	}
	gate := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { cap.connect(w, r, address) }),
		MaxHeaderBytes: 4096, ReadHeaderTimeout: 2 * time.Second}
	defer gate.Close()
	go func() { _ = gate.Serve(unix) }()

	for _, name := range []string{"pid", "net"} {
		link, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil {
			return err
		}
		receipt["host_"+name] = link
	}
	control := namespace(stage, sources, "control", nil)
	control.Stdout, control.Stderr = os.Stdout, os.Stderr
	if err := control.Start(); err != nil {
		return err
	}
	controlDone := make(chan error, 1)
	go func() { controlDone <- control.Wait() }()
	var exited atomic.Bool
	defer func() {
		if !exited.Load() {
			_ = control.Process.Kill()
			<-controlDone
		}
	}()

	portFile := filepath.Join(fixture, "proxy-port")
	deadline := time.Now().Add(25 * time.Second)
	var port string
	for port == "" && time.Now().Before(deadline) {
		select {
		case err := <-controlDone:
			exited.Store(true)
			return fmt.Errorf("control stopped before proxy startup: %v", err)
		case <-time.After(30 * time.Millisecond):
			if value, err := os.ReadFile(portFile); err == nil {
				port = strings.TrimSpace(string(value))
			}
		}
	}
	if port == "" {
		return errors.New("proxy did not start")
	}
	worker := namespace(stage, sources, "worker", []string{port})
	output, err := worker.Output()
	if err != nil {
		return fmt.Errorf("worker conformance: %w", err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "worker.json"), output, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(fixture, "worker-checked"), []byte("ready\n"), 0600); err != nil {
		return err
	}

	select {
	case err := <-controlDone:
		exited.Store(true)
		return err
	case <-time.After(90 * time.Second):
		return errors.New("control did not close")
	}
}
