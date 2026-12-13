package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

func TestNativeCodexControlPlanRejectsCustomMCPPath(t *testing.T) {
	for _, raw := range []string{
		`{"MCP":true,"PiMCPPath":"` + retiredMCPPath + `"}`,
		`{"MCP":true}{}`,
	} {
		if _, err := decodeNativeControlPlan(raw); !errors.Is(err, domain.Invalid) {
			t.Fatalf("invalid control plan accepted: %v", err)
		}
	}
	plan, err := decodeNativeControlPlan(`{"MCP":true}`)
	if err != nil || !plan.MCP {
		t.Fatal("member tool binding was lost")
	}
}

func TestNativeCodexControlMCPURL(t *testing.T) {
	for _, test := range []struct {
		endpoint string
		want     string
	}{
		{"http://127.0.0.1:6373" + domain.MemberMCPPath, "http://" + nativeControlAddress(nativeControlMCPPort) + domain.MemberMCPPath},
		{"http://[::1]:80" + domain.MemberMCPPath, "http://" + nativeControlAddress(nativeControlMCPPort) + domain.MemberMCPPath},
		{"http://127.0.0.1:6373" + retiredMCPPath, ""},
		{"http://localhost:6373" + domain.MemberMCPPath, ""},
		{"http://192.0.2.1:6373" + domain.MemberMCPPath, ""},
		{"http://127.0.0.1" + domain.MemberMCPPath, ""},
		{"http://127.0.0.1:0" + domain.MemberMCPPath, ""},
		{"http://127.0.0.1:6373" + domain.MemberMCPPath + "?", ""},
		{"http://fixture@127.0.0.1:6373" + domain.MemberMCPPath, ""},
	} {
		got, err := nativeControlMCPURL(test.endpoint)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Fatalf("%s: got %q, %v; want %q", test.endpoint, got, err, test.want)
		}
	}
}

func TestNativeCodexControlMCPBridgeChecksTargetAndStopsStreams(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var upstreamCalls atomic.Int32
	upstreamDone := make(chan struct{})
	upstream := httptest.NewUnstartedServer(nil)
	authority := upstream.Listener.Addr().String()
	upstream.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if r.Host != authority || r.URL.Path != domain.MemberMCPPath || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != "http://unchanged.fixture.invalid" ||
			r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("X-Forwarded-Host") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: fixture-mcp\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamDone)
	})
	upstream.Start()
	t.Cleanup(upstream.Close)
	socket := filepath.Join(nativeControlFixtureDir(t), "m")
	bridge, err := startNativeControlSessionMCPBridge(ctx, socket, upstream.URL+domain.MemberMCPPath, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	for _, test := range []struct {
		method, path, host string
		status             int
		bearers            []string
	}{
		{http.MethodPost, retiredMCPPath, "", http.StatusNotFound, nil},
		{http.MethodPost, domain.MemberMCPPath + "?scope=other", "", http.StatusNotFound, nil},
		{http.MethodPost, domain.MemberMCPPath, "incorrect.fixture.invalid", http.StatusForbidden, nil},
		{http.MethodGet, domain.MemberMCPPath, "", http.StatusMethodNotAllowed, nil},
		{http.MethodPost, domain.MemberMCPPath, "", http.StatusForbidden, nil},
		{http.MethodPost, domain.MemberMCPPath, "", http.StatusForbidden, []string{"Bearer another-session"}},
		{http.MethodPost, domain.MemberMCPPath, "", http.StatusForbidden, []string{"Bearer synthetic", "Bearer another-session"}},
	} {
		request, err := http.NewRequestWithContext(ctx, test.method,
			"http://"+nativeControlAddress(nativeControlMCPPort)+test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if test.host != "" {
			request.Host = test.host
		}
		for _, authorization := range test.bearers {
			request.Header.Add("Authorization", authorization)
		}
		resp, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != test.status {
			t.Fatalf("request %s %s: got %d; want %d", test.method, test.path, resp.StatusCode, test.status)
		}
	}
	if got := upstreamCalls.Load(); got != 0 {
		t.Fatalf("rejected requests reached the host: %d", got)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+nativeControlAddress(nativeControlMCPPort)+domain.MemberMCPPath, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "http://unchanged.fixture.invalid")
	request.Header.Set("Authorization", "Bearer synthetic")
	request.Header.Set("X-Forwarded-Host", "incorrect.fixture.invalid")
	resp, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || resp.StatusCode != http.StatusOK || line != "data: fixture-mcp\n" {
		t.Fatalf("fixed authority or flush failed: status %d, line %q, error %v", resp.StatusCode, line, err)
	}
	closed := make(chan error, 2)
	for range 2 {
		go func() { closed <- bridge.Close() }()
	}
	for range 2 {
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent MCP bridge close did not complete")
		}
	}
	select {
	case <-upstreamDone:
	case <-ctx.Done():
		t.Fatal("host MCP stream survived bridge close")
	}
}

const nativeControlFixtureMarker = "agent-workspace-test-native-control"

func TestNativeCodexControlKernelBoundary(t *testing.T) {
	if len(os.Args) >= 3 && os.Args[len(os.Args)-2] == nativeControlFixtureMarker {
		checkNativeControlKernelBoundary(t, os.Args[len(os.Args)-1])
		return
	}
	required := os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1"
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		if required {
			t.Fatal(err)
		}
		t.Skip("bubblewrap is unavailable")
	}
	root := nativeControlFixtureDir(t)
	t.Setenv("AW_CONTROL_SECRET_CANARY", "fixture-only")
	spec := nativeCodexControlSpec{Profile: filepath.Join(root, "p"), ProjectDir: filepath.Join(root, "project"),
		AuthPath: filepath.Join(root, "auth"), ConfigPath: filepath.Join(root, "config"),
		EnvironmentsPath: filepath.Join(root, "environments"), EgressSocket: filepath.Join(root, "e"),
		WorkerSocket: filepath.Join(root, "w"), MCPSocket: filepath.Join(root, "m")}
	for _, directory := range []string{spec.Profile, spec.ProjectDir} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, value := range map[string]string{
		spec.AuthPath: "fixture-auth", spec.ConfigPath: "", spec.EnvironmentsPath: "",
		filepath.Join(spec.ProjectDir, "input"):     "fixture-project",
		filepath.Join(spec.Profile, "state-marker"): "fixture-existing-state",
	} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	oldAuth := filepath.Join(spec.Profile, "auth.json")
	if err := os.Symlink(spec.AuthPath, oldAuth); err != nil {
		t.Fatal(err)
	}
	oldConfig := filepath.Join(spec.Profile, "config.toml")
	if err := os.Symlink(filepath.Join(root, "stale-config"), oldConfig); err != nil {
		t.Fatal(err)
	}

	nativeControlFixtureSocket(t, spec.EgressSocket, func(client *net.UnixConn) {
		request, err := http.ReadRequest(bufio.NewReader(client))
		if err == nil && request.Method == http.MethodConnect && request.Host == "model.fixture.invalid:443" {
			_, _ = io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		}
	})
	nativeControlFixtureSocket(t, spec.WorkerSocket, func(client *net.UnixConn) {
		_, _ = io.WriteString(client, "fixture-worker")
	})
	mcp := httptest.NewUnstartedServer(nil)
	mcpHost := mcp.Listener.Addr().String()
	mcp.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != mcpHost || r.URL.Path != domain.MemberMCPPath || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, "fixture-mcp")
	})
	mcp.Start()
	t.Cleanup(mcp.Close)
	bridge, err := startNativeControlMCPBridge(t.Context(), spec.MCPSocket, mcp.URL+domain.MemberMCPPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command, err := nativeCodexControlCommand(executable,
		[]string{"-test.run=^TestNativeCodexControlKernelBoundary$", "--", nativeControlFixtureMarker, spec.AuthPath}, spec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := context.AfterFunc(ctx, func() { _ = command.Process.Kill() })
	defer deadline()
	err = command.Wait()
	if err != nil && !required && strings.Contains(output.String(), "Operation not permitted") {
		t.Skipf("unprivileged namespace creation is unavailable: %s", output.String())
	}
	if err != nil || !strings.Contains(output.String(), "native-control-kernel-boundary=passed") {
		t.Fatalf("Linux control boundary did not pass: %v\n%s", err, output.String())
	}
	auth, err := os.ReadFile(spec.AuthPath)
	if err != nil || string(auth) != "fixture-auth" {
		t.Fatalf("original authentication data changed: %v", err)
	}
	for _, link := range []string{oldAuth, oldConfig} {
		if _, err := os.Readlink(link); err != nil {
			t.Fatalf("original profile link changed: %v", err)
		}
	}
	t.Log(strings.TrimSpace(output.String()))
}

func nativeControlFixtureDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func nativeControlFixtureSocket(t *testing.T, path string, serve func(*net.UnixConn)) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	go func() {
		peer, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer peer.Close()
		_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
		serve(peer)
	}()
}

func checkNativeControlKernelBoundary(t *testing.T, hostAuth string) {
	if _, found := os.LookupEnv("AW_CONTROL_SECRET_CANARY"); found {
		t.Fatal("ambient host environment reached the controller")
	}
	profile := os.Getenv("CODEX_HOME")
	localAuth := filepath.Join(profile, "auth.json")
	for path, expected := range map[string]string{
		localAuth: "fixture-auth", "input": "fixture-project",
		filepath.Join(os.Getenv("CODEX_SQLITE_HOME"), "state-marker"): "fixture-existing-state",
	} {
		actual, err := os.ReadFile(path)
		if err != nil || string(actual) != expected {
			t.Fatalf("fixture %s unavailable: %v", filepath.Base(path), err)
		}
	}
	for _, path := range []string{hostAuth, localAuth, "input"} {
		file, err := os.OpenFile(path, os.O_WRONLY, 0600)
		if err == nil {
			file.Close()
			t.Fatalf("write unexpectedly permitted: %s", filepath.Base(path))
		}
		if !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EPERM) &&
			!errors.Is(err, unix.EROFS) && (path != hostAuth || !errors.Is(err, unix.ENOENT)) {
			t.Fatalf("unexpected write error for %s: %v", filepath.Base(path), err)
		}
	}
	if err := os.WriteFile(filepath.Join(profile, "sessions", "new"), []byte("fixture-session"), 0600); err != nil {
		t.Fatal(err)
	}

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	if conn, err := dialer.DialContext(t.Context(), "tcp4", nativeControlAddress(nativeControlDeniedPort)); err == nil {
		conn.Close()
		t.Fatal("authentication override port was reachable")
	} else if !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EPERM) {
		t.Fatalf("authentication port was not denied by Landlock: %v", err)
	}
	pemFile, err := os.ReadFile(os.Getenv("CODEX_CA_CERTIFICATE"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemFile) {
		t.Fatal("private proxy CA did not parse")
	}
	proxy, err := tls.DialWithDialer(dialer, "tcp4", nativeControlAddress(nativeControlEgressPort),
		&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	_ = proxy.SetDeadline(time.Now().Add(3 * time.Second))
	_, err = io.WriteString(proxy, "CONNECT model.fixture.invalid:443 HTTP/1.1\r\nHost: model.fixture.invalid:443\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(proxy).ReadString('\n')
	if err != nil || !strings.Contains(line, "200 Connection Established") {
		t.Fatalf("TLS proxy did not reach the fixed host gate: %q, %v", line, err)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post("http://"+nativeControlAddress(nativeControlMCPPort)+domain.MemberMCPPath, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "fixture-mcp" {
		t.Fatalf("MCP bridge returned unexpected data: %v", err)
	}
	worker, err := dialer.DialContext(t.Context(), "unix", nativeControlWorkerSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	data, err := io.ReadAll(worker)
	if err != nil || string(data) != "fixture-worker" {
		t.Fatalf("worker relay returned unexpected data: %v", err)
	}
	fmt.Println("native-control-kernel-boundary=passed")
}
