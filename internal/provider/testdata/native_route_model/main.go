package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := checkControl(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("model-only-kernel-boundary=passed")
}

func checkControl() error {
	profile := os.Getenv("CODEX_HOME")
	alias := filepath.Join(profile, "auth.json")
	body, err := os.ReadFile(alias)
	if err != nil || string(body) != "synthetic-auth" {
		return errors.New("read-only credential alias unavailable")
	}
	if err := os.WriteFile(alias, []byte("overwrite"), 0600); !denied(err) && !errors.Is(err, syscall.EROFS) {
		return fmt.Errorf("credential alias write: %v", err)
	}
	for _, path := range []string{os.Args[2], os.Args[3], "/.agent-workspace/codex-worker.sock", "/.agent-workspace/codex-mcp.sock"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) && !denied(err) {
			return fmt.Errorf("ungranted path visible: %s: %v", path, err)
		}
	}
	if err := exec.Command("/usr/bin/true").Run(); !denied(err) {
		return fmt.Errorf("system executable: %v", err)
	}
	for _, name := range []string{"CODEX_REFRESH_TOKEN_URL_OVERRIDE", "CODEX_REVOKE_TOKEN_URL_OVERRIDE"} {
		if !strings.HasPrefix(os.Getenv(name), "https://127.0.0.1:31803/oauth/") {
			return fmt.Errorf("missing restricted %s", name)
		}
	}
	for _, addr := range []string{"127.0.0.1:31802", "127.0.0.1:31803"} {
		if err := checkTCPDenied(addr); err != nil {
			return err
		}
	}
	if os.Args[1] == "offline" {
		if os.Getenv("HTTPS_PROXY") != "" || os.Getenv("CODEX_CA_CERTIFICATE") != "" {
			return errors.New("offline environment advertised a proxy")
		}
		return checkTCPDenied("127.0.0.1:31801")
	}
	for _, test := range []struct {
		target string
		status int
	}{
		{"api.openai.com:443", http.StatusForbidden},
		{"auth.openai.com:443", http.StatusForbidden},
		{"chatgpt.com:443", http.StatusOK},
	} {
		if err := checkTunnel(test.target, test.status); err != nil {
			return err
		}
	}
	return nil
}

func denied(err error) bool {
	return errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

func checkTCPDenied(addr string) error {
	conn, err := net.DialTimeout("tcp4", addr, time.Second)
	if conn != nil {
		_ = conn.Close()
	}
	if !denied(err) {
		return fmt.Errorf("connect %s: %v", addr, err)
	}
	return nil
}

func checkTunnel(authority string, status int) error {
	if os.Getenv("HTTPS_PROXY") != "https://127.0.0.1:31801" {
		return errors.New("isolated HTTPS loopback proxy unavailable")
	}
	cert, err := os.ReadFile(os.Getenv("CODEX_CA_CERTIFICATE"))
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		return errors.New("invalid isolated proxy CA")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp4", "127.0.0.1:31801",
		&tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(conn, "CONNECT %[1]s HTTP/1.1\r\nHost: %[1]s\r\n\r\n", authority); err != nil {
		return err
	}
	in := bufio.NewReader(conn)
	response, err := http.ReadResponse(in, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	if response.StatusCode != status {
		return fmt.Errorf("CONNECT %s: got %d want %d", authority, response.StatusCode, status)
	}
	if status == http.StatusOK {
		if _, err := io.WriteString(conn, "request\n"); err != nil {
			return err
		}
		reply, err := in.ReadString('\n')
		if err != nil || reply != "fixture-model\n" {
			return fmt.Errorf("synthetic tunnel reply: %q, %v", reply, err)
		}
	}
	return nil
}
