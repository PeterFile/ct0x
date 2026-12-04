package provider

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDarwinInstalledMessageRoute(t *testing.T) {
	executable := os.Getenv("AW_ROUTE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_ROUTE_CODEX_EXECUTABLE to the installed Codex 0.172.0")
	}
	if _, err := exec.LookPath("zstd"); err != nil {
		t.Fatal("the installed CLI loopback fixture requires zstd")
	}
	base := canonicalPath(t.TempDir())
	authRoot := filepath.Join(base, "synthetic-host")
	if err := os.Mkdir(authRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", authRoot)
	auth, access := createDarwinRouteOAuthFixture(t, authRoot)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	p := New("", executable, base)
	host, err := p.messageRouteHost(ctx)
	if err != nil {
		t.Fatalf("bind fixed executable and synthetic credentials: %v", err)
	}
	zone := filepath.Join(base, "control")
	if err := os.Mkdir(zone, 0700); err != nil {
		t.Fatal(err)
	}
	c := routeControl{dir: zone, home: filepath.Join(zone, "home"), cwd: filepath.Join(zone, "cwd"), tmp: filepath.Join(zone, "tmp"),
		profile: filepath.Join(zone, "codex"), auth: host.auth, alias: filepath.Join(zone, "codex", "auth.json"), executable: host.executable}
	if err := c.prepare(); err != nil {
		t.Fatal(err)
	}
	proxy, model, caPath, connects, posts := darwinRouteModelFixture(t, ctx, zone, access, routeFixtureProposal)
	defer model.Close()
	defer proxy.Close()
	if err := c.checkLogin(ctx); err != nil {
		t.Fatalf("offline synthetic account check: %v", err)
	}
	var stderr bytes.Buffer
	router := &MessageRouteClient{prepare: func(ctx context.Context) (routeLaunch, error) {
		cmd, err := c.command(ctx, strings.TrimPrefix(proxy.URL, "http://"), "app-server", "--strict-config", "--listen", "stdio://")
		if err != nil {
			return routeLaunch{}, err
		}
		cmd.Env = append(cmd.Env, "CODEX_CA_CERTIFICATE="+caPath)
		cmd.Stderr = &stderr
		return routeLaunch{command: cmd, dir: c.cwd, current: host.current, cleanup: func() {}}, nil
	}}
	proposal, err := router.ProposeMessageRoute(ctx, fixtureRouteRequest(t))
	if err != nil || proposal.GoalSummary != "只讨论" || proposal.Acceptance == nil ||
		proposal.Acceptance.Quote != "全部回归检查通过" || connects.Load() < 1 || posts.Load() != 1 {
		t.Fatalf("proposal=%+v; %v; CONNECT=%d; POST=%d; stderr=%s", proposal, err, connects.Load(), posts.Load(), strings.ReplaceAll(stderr.String(), access, "<fixture>"))
	}
	after, err := os.ReadFile(host.auth)
	if err != nil || !bytes.Equal(after, auth) {
		t.Fatalf("synthetic original login changed: %v", err)
	}
	t.Logf("installed=%s production Seatbelt, CONNECT=%d model_posts=%d auth_unchanged=true",
		host.executable.version(), connects.Load(), posts.Load())
}

func createDarwinRouteOAuthFixture(t *testing.T, root string) ([]byte, string) {
	t.Helper()
	now := time.Now().UTC()
	claim, err := json.Marshal(map[string]any{"email": "fixture@example.invalid", "exp": now.Add(time.Hour).Unix(),
		"https://api.openai.com/auth": map[string]string{"chatgpt_plan_type": "plus",
			"chatgpt_user_id": "fixture-user", "chatgpt_account_id": "fixture-account"}})
	if err != nil {
		t.Fatal(err)
	}
	token := "Zml4dHVyZQ." + base64.RawURLEncoding.EncodeToString(claim) + ".Zml4dHVyZQ"
	body, err := json.Marshal(map[string]any{"auth_mode": "chatgpt", "last_refresh": now.Format(time.RFC3339),
		"tokens": map[string]string{"id_token": token, "access_token": token,
			"refresh_token": "synthetic-offline-refresh", "account_id": "fixture-account"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "auth.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	return body, token
}

func darwinRouteModelFixture(t *testing.T, ctx context.Context, dir, access, proposal string) (*httptest.Server, *httptest.Server, string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	cert, ca := darwinRouteFixtureTLS(t)
	caPath := filepath.Join(dir, "fixture-ca.pem")
	if err := os.WriteFile(caPath, ca, 0600); err != nil {
		t.Fatal(err)
	}
	var connects, posts atomic.Int32
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+access {
			http.Error(w, "expected synthetic login", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/backend-api/wham/accounts/check":
				t.Log("synthetic backend served the CLI's read-only workspace routing check")
				_, _ = io.WriteString(w, `{"accounts":[{"id":"fixture-account","name":"Fixture","workspace_backend_origin":"NO_CONSTRAINT","account_routing_override":"NO_CONSTRAINT"}]}`)
				return
			case "/backend-api/codex/models":
				t.Log("synthetic backend served the model catalog")
				_, _ = io.WriteString(w, `{"models":[]}`)
				return
			case "/backend-api/wham/settings/user":
				_, _ = io.WriteString(w, `{}`)
				return
			case "/backend-api/codex/responses":
				t.Log("synthetic backend requested the native WebSocket to HTTP fallback")
				w.WriteHeader(http.StatusUpgradeRequired)
				return
			}
		}
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("unexpected isolated model request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err == nil && r.Header.Get("Content-Encoding") == "zstd" {
			decoder := exec.CommandContext(r.Context(), "zstd", "-d", "-c", "-q")
			decoder.Stdin = bytes.NewReader(body)
			body, err = decoder.Output()
		}
		if err != nil {
			http.Error(w, "invalid fixture request body", http.StatusBadRequest)
			return
		}
		var request struct {
			Tools []struct{ Type, Name string }
			Text  struct {
				Format struct {
					Type   string
					Strict bool
					Schema struct {
						Properties map[string]json.RawMessage
					}
				}
			}
		}
		format := &request.Text.Format
		if err := json.Unmarshal(body, &request); err != nil || len(request.Tools) != 0 || format.Type != "json_schema" || !format.Strict ||
			format.Schema.Properties["acceptance_criterion"] == nil || format.Schema.Properties["objective_ref"] == nil {
			t.Errorf("expected no tools and the strict route schema, got tools=%v schemaType=%q strict=%t parse=%v",
				request.Tools, format.Type, format.Strict, err)
			http.Error(w, "unexpected fixture model request shape", http.StatusBadRequest)
			return
		}
		t.Logf("synthetic model observed tools %v", request.Tools)
		posts.Add(1)
		t.Logf("synthetic HTTPS model received %s %s with structured response schema", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": "local-fixture-route"}},
			{"type": "response.output_item.done", "item": map[string]any{"type": "message", "role": "assistant", "id": "fixture-proposal",
				"content": []map[string]string{{"type": "output_text", "text": proposal}}}},
			{"type": "response.completed", "response": map[string]any{"id": "local-fixture-route",
				"usage": map[string]any{"input_tokens": 5, "output_tokens": 2, "total_tokens": 7}}},
		} {
			data, _ := json.Marshal(frame)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame["type"], data)
		}
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	proxy := httptest.NewServer(routeProxyHandler(ctx, func(ctx context.Context, network, dest string) (net.Conn, error) {
		if network != "tcp" || dest != "chatgpt.com:443" {
			return nil, fmt.Errorf("unexpected model destination")
		}
		connects.Add(1)
		t.Log("permitted CONNECT chatgpt.com:443 redirected within fixture")
		return (&net.Dialer{}).DialContext(ctx, network, model.Listener.Addr().String())
	}))
	return proxy, model, caPath, &connects, &posts
}

func darwinRouteFixtureTLS(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	generate := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	rootKey, leafKey := generate(), generate()
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Offline route rendezvous"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true,
		IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{"chatgpt.com"}, NotBefore: root.NotBefore, NotAfter: root.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})
}
