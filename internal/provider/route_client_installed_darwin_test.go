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
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

type darwinModelFixtureReply struct {
	browserModel    string
	proposal        string
	schemaFields    []string
	expectedContent []string
	withheldContent []string
	inputSequence   []string
}

func TestDarwinInstalledMessageRoute(t *testing.T) {
	mode := os.Getenv("AW_ROUTE_LOOPBACK_TRANSPORT")
	if mode == "" {
		mode = "sse-retry"
	}
	if mode != "sse-retry" && mode != "unauthorized" {
		t.Fatal("AW_ROUTE_LOOPBACK_TRANSPORT must be sse-retry or unauthorized")
	}
	fixture := darwinModelFixtureReply{proposal: routeFixtureProposal, schemaFields: []string{"supplemental_requirement", "objective_ref"}}
	runDarwinInstalledModel(t, fixture, mode, func(ctx context.Context, prepare func(context.Context) (routeLaunch, error)) error {
		router := NewMessageRouter(fixtureCodexMachineModels(t, prepare))
		proposal, err := router.ProposeMessageRoute(ctx, fixtureRouteRequest(t))
		if mode == "unauthorized" {
			if !errors.Is(err, domain.Unavailable) || proposal.Intent != "" {
				return errors.New("rejected synthetic OAuth produced an accepted route")
			}
			return nil
		}
		if err != nil || proposal.GoalSummary != "只讨论" || proposal.Requirement == nil || proposal.Requirement.Quote != "保留原有测试" {
			return fmt.Errorf("synthetic route proposal did not validate: %v", err)
		}
		return nil
	})
}

func TestDarwinInstalledCodexRoutePool(t *testing.T) {
	first, second := "fixture-first-routing-source", "fixture-second-routing-source"
	fixture := darwinModelFixtureReply{
		proposal: `{"value":"fixture"}`, schemaFields: []string{"value"}, inputSequence: []string{first, second},
	}
	runDarwinInstalledModel(t, fixture, "pool", func(ctx context.Context, prepare func(context.Context) (routeLaunch, error)) error {
		var starts int
		pool := newProtectedRoutePool()
		setup := codexProtectedRoute(func(lifetime context.Context) (routeLaunch, error) {
			starts++
			return prepare(lifetime)
		})
		defer func() {
			if err := pool.close(); err != nil {
				t.Error(err)
			}
		}()

		var previous domain.ProcessIdentity
		for _, marker := range fixture.inputSequence {
			reply, err := pool.run(ctx, MachineModelRequest{
				Purpose: MachineModelRoute,
				Prompt:  marker, Instructions: "Return a JSON object for this synthetic routing test.",
				MaxOutput: 128,
				Schema:    []byte(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`),
			}, setup)
			if err != nil || reply.State != domain.CompactionCompleted || reply.Text != fixture.proposal || pool.worker == nil {
				return fmt.Errorf("protected route did not complete: state=%q error=%w", reply.State, err)
			}
			identity := pool.worker.wire.identity
			if previous != (domain.ProcessIdentity{}) && identity != previous {
				return errors.New("second routing request did not reuse the original process")
			}
			previous = identity
		}
		if starts != 1 || pool.worker.uses != 2 {
			return fmt.Errorf("process starts=%d distinct temporary sessions=%d", starts, pool.worker.uses)
		}
		t.Logf("model requests=2, process starts=1, distinct temporary sessions=2")
		if err := pool.close(); err != nil {
			return err
		}
		if err := syscall.Kill(-previous.PGID, 0); !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("pool close left a route process: %v", err)
		}
		return nil
	})
}

func TestDarwinInstalledSummaryModel(t *testing.T) {
	scope := domain.Scope{ProjectID: "fixture-private-summary-project", ChannelID: "fixture-private-summary-channel"}
	prior := contextpack.Source{Scope: scope, ID: "fixture-private-summary-prior", Sequence: 8}
	current := contextpack.Source{Scope: scope, ID: "fixture-private-summary-current", Sequence: 13}
	snapshot := contextpack.SummarySnapshot{Scope: scope, SessionID: "fixture-private-summary-session", Generation: "fixture-private-summary-generation",
		ContextRevision: "fixture-private-summary-context", AuthorityRevision: "fixture-private-summary-authority", PriorAnchor: prior}
	const first = "earlier-summary-evidence-fixture"
	const second = "retain-summary-evidence-fixture"
	evidence := []contextpack.SummaryEvidence{
		{Message: domain.Message{Scope: scope, ID: prior.ID, Sequence: prior.Sequence, SourceKind: domain.SourceUser, Content: first}},
		{Message: domain.Message{Scope: scope, ID: current.ID, Sequence: current.Sequence, SourceKind: domain.SourceMember, Content: second}},
	}
	request, err := contextpack.PrepareSummary(snapshot, evidence)
	if err != nil {
		t.Fatal(err)
	}
	fixture := darwinModelFixtureReply{
		proposal:     `{"schema":2,"claims":[{"kind":"observation","text":"已验证过往记录","refs":["s1"]}],"keep_verbatim":["s2"]}`,
		schemaFields: []string{"schema", "claims", "keep_verbatim"}, expectedContent: []string{first, second},
		withheldContent: []string{"fixture-private-summary-"},
	}
	runDarwinInstalledModel(t, fixture, "sse-retry", func(ctx context.Context, prepare func(context.Context) (routeLaunch, error)) error {
		client := NewSummaryModel(fixtureCodexMachineModels(t, prepare))
		var process domain.ProcessIdentity
		receipt, err := client.SummarizeWithLaunch(ctx, request.ModelInput(), func(event domain.ProviderEvent) error {
			process = *event.Process
			if event.Selection.ID != "codex" {
				return fmt.Errorf("summary launched under provider %q", event.Selection.ID)
			}
			state, err := inspectProcess(ctx, process)
			if err != nil || state != domain.ProcessMatching {
				return fmt.Errorf("summary launch state=%s: %v", state, err)
			}
			return nil
		})
		if err != nil || receipt.State != domain.CompactionCompleted || receipt.ProviderID != "codex" || receipt.Model == "" {
			return fmt.Errorf("summary state=%s provider=%s model=%s error=%v", receipt.State, receipt.ProviderID, receipt.Model, err)
		}
		if state, err := inspectProcess(ctx, receipt.Process); err != nil || state != domain.ProcessAbsent || receipt.Process != process {
			return fmt.Errorf("summary did not return the gated group's exit: %s %v", state, err)
		}
		accounting := receipt.Accounting
		wantUsage := domain.Usage{InputTokens: 5, CacheReadTokens: 2, OutputTokens: 2}
		if accounting == nil || accounting.Usage == nil || *accounting.Usage != wantUsage || !accounting.Complete ||
			accounting.CacheWriteTokens == nil || *accounting.CacheWriteTokens != 1 || accounting.Cost != nil || len(accounting.ResponseIDs) != 0 {
			return fmt.Errorf("summary did not inherit observed usage: %+v", accounting)
		}
		summary, err := request.BindProposal(receipt.Proposal)
		if err != nil {
			return err
		}
		if summary.CoverageAnchor != current || summary.Binding.Snapshot.PriorAnchor != prior || len(summary.Retained) != 1 || summary.Retained[0] != current {
			return fmt.Errorf("summary lost coverage or retained source: %+v", summary)
		}
		if err := contextpack.VerifySummary(summary, snapshot, evidence); err != nil {
			return err
		}
		t.Logf("summary model=%s coverage=%d prior=%d input=%d cache_read=%d cache_write=%d output=%d complete=%t",
			receipt.Model, summary.CoverageAnchor.Sequence, prior.Sequence, accounting.Usage.InputTokens, accounting.Usage.CacheReadTokens,
			*accounting.CacheWriteTokens, accounting.Usage.OutputTokens, accounting.Complete)
		return nil
	})
}

func runDarwinInstalledModel(t *testing.T, reply darwinModelFixtureReply, mode string,
	run func(context.Context, func(context.Context) (routeLaunch, error)) error) {
	t.Helper()
	executable := os.Getenv("AW_ROUTE_CODEX_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_ROUTE_CODEX_EXECUTABLE to the installed Codex executable")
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

	r := testRegistry(t, map[string]string{"codex": executable}, base)
	entry, _ := r.lookup("codex")
	p := entry.driver.(*codexDriver)
	host, err := p.messageRouteHost(ctx)
	if err != nil {
		t.Fatalf("bind fixed executable and synthetic credentials: %v", err)
	}
	zone := filepath.Join(base, "control")
	if err := os.Mkdir(zone, 0700); err != nil {
		t.Fatal(err)
	}
	host.browserModel = reply.browserModel
	if host.browserModel != "" && !verifiedBrowser.allows(p.spec, runtime.GOOS, host.executable.version, host.browserModel) {
		t.Fatal("installed CLI is outside the verified model set")
	}
	c := routeControl{browser: host.browserModel != "", dir: zone, home: filepath.Join(zone, "home"), cwd: filepath.Join(zone, "cwd"), tmp: filepath.Join(zone, "tmp"),
		profile: filepath.Join(zone, "codex"), auth: host.auth, alias: filepath.Join(zone, "codex", "auth.json"), executable: host.executable}
	if err := c.prepare(); err != nil {
		t.Fatal(err)
	}
	model, syntheticCA, posts := darwinRouteModelFixture(t, access, mode, reply)
	defer model.Close()
	var connects atomic.Int32
	prepare := func(ctx context.Context) (routeLaunch, error) {
		proxy, err := startDarwinModelEgress(ctx, c.proxyCAPath(), syntheticCA, nativeChatGPTOnly, func(ctx context.Context, network, dest string) (net.Conn, error) {
			if network != "tcp" || dest != "chatgpt.com:443" {
				t.Error("unexpected model destination")
				return nil, errors.New("unexpected model destination")
			}
			connects.Add(1)
			return (&net.Dialer{}).DialContext(ctx, "tcp4", model.Listener.Addr().String())
		})
		if err != nil {
			return routeLaunch{}, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(syntheticCA) {
			t.Fatal("invalid loopback CA")
		}
		l, err := c.modelLaunch(ctx, host, proxy, roots)
		if err != nil {
			_ = proxy.Close()
			return routeLaunch{}, err
		}
		l.cleanup = func() {}
		return l, nil
	}
	if err := run(ctx, prepare); err != nil {
		t.Fatalf("installed model turn: %v", err)
	}
	if connects.Load() < 1 || posts.Load() < 1 || (mode == "sse-retry" && posts.Load() != 2) || (reply.browserModel != "" && posts.Load() != 1) {
		t.Fatalf("unexpected fixture transport mode=%s CONNECT=%d model_attempts=%d", mode, connects.Load(), posts.Load())
	}

	if reply.browserModel != "" {
		if _, err := os.Lstat(c.alias); !os.IsNotExist(err) {
			t.Fatal("authentication reload alias survived dispatch")
		}
	}
	after, err := os.ReadFile(host.auth)
	if err != nil || !bytes.Equal(after, auth) {
		t.Fatalf("synthetic original login changed: %v", err)
	}
	t.Logf("installed=%s production Seatbelt, CONNECT=%d model_attempts=%d auth_unchanged=true",
		host.executable.version, connects.Load(), posts.Load())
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

func darwinRouteModelFixture(t *testing.T, access, mode string, reply darwinModelFixtureReply) (*httptest.Server, []byte, *atomic.Int32) {
	t.Helper()
	cert, ca := darwinRouteFixtureTLS(t)
	var posts atomic.Int32
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n int32
		if reply.browserModel != "" {
			if r.Method == http.MethodPost {
				n = posts.Add(1)
			}
			if r.Header.Get(browserChannelHeader) != "" || r.Method == http.MethodPost && r.Header.Get("Authorization") != "Bearer "+access {
				t.Error("unexpected local binding or model account")
			}
		}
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
		if reply.browserModel != "" {
			var data struct {
				Model string
				Tools []json.RawMessage
			}
			if json.Unmarshal(body, &data) != nil || data.Model != reply.browserModel || len(data.Tools) != 0 || !bytes.Contains(body, []byte("controlled-selection")) || r.URL.Path != "/backend-api/codex/responses" {
				t.Errorf("unexpected request model=%t tools=%d input=%t path=%t", data.Model == reply.browserModel, len(data.Tools), bytes.Contains(body, []byte("controlled-selection")), r.URL.Path == "/backend-api/codex/responses")
				http.Error(w, "invalid browser request", http.StatusBadRequest)
				return
			}
		} else if !darwinRouteStrictModelRequest(t, body, reply) {
			http.Error(w, "unexpected fixture model request shape", http.StatusBadRequest)
			return
		}
		if reply.browserModel == "" {
			n = posts.Add(1)
		}
		if len(reply.inputSequence) > 0 {
			if n > int32(len(reply.inputSequence)) || !bytes.Contains(body, []byte(reply.inputSequence[n-1])) {
				t.Error("routing request lost its source")
				http.Error(w, "invalid fixture input", http.StatusBadRequest)
				return
			}
			for index, previous := range reply.inputSequence {
				if index != int(n)-1 && bytes.Contains(body, []byte(previous)) {
					t.Error("routing request carried another request's source")
					http.Error(w, "invalid fixture input", http.StatusBadRequest)
					return
				}
			}
		}
		if reply.browserModel != "" {
			switch mode {
			case "redirect-307", "redirect-308", "not-modified":
				status := map[string]int{"redirect-307": 307, "redirect-308": 308, "not-modified": 304}[mode]
				w.Header().Set("Location", "/backend-api/codex/responses")
				w.WriteHeader(status)
				return
			}
		}
		if mode == "unauthorized" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"synthetic authorization rejected","code":"invalid_api_key"}}`)
			return
		}
		if reply.browserModel == "" {
			t.Logf("synthetic HTTPS model received %s %s with structured response schema", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := darwinRouteResponseEvents(fmt.Sprintf("synthetic-sse-%d", n), reply.proposal)
		if (mode == "sse-retry" || mode == "browser-lost") && n == 1 {
			events = events[:1]
			t.Log("synthetic SSE inference ended before completion")
		}
		for _, frame := range events {
			data, _ := json.Marshal(frame)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame["type"], data)
		}
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	return model, ca, &posts
}

func darwinRouteStrictModelRequest(t *testing.T, raw []byte, reply darwinModelFixtureReply) bool {
	t.Helper()
	var request struct {
		Model string
		Tools []struct{ Type, Name string }
		Text  struct {
			Format struct {
				Type   string
				Strict bool
				Schema struct {
					Properties           map[string]json.RawMessage
					Required             []string
					AdditionalProperties *bool
				}
			}
		}
	}
	format := &request.Text.Format
	if err := json.Unmarshal(raw, &request); err != nil || request.Model == "" || len(request.Tools) != 0 || format.Type != "json_schema" || !format.Strict ||
		format.Schema.AdditionalProperties == nil || *format.Schema.AdditionalProperties {
		t.Errorf("expected no tools and strict fixture schema, got tools=%d schemaType=%q strict=%t parse=%v",
			len(request.Tools), format.Type, format.Strict, err)
		return false
	}
	t.Logf("synthetic upstream protected model=%s", request.Model)
	for _, field := range reply.schemaFields {
		if format.Schema.Properties[field] == nil || !slices.Contains(format.Schema.Required, field) {
			t.Errorf("strict fixture schema did not require %s", field)
			return false
		}
	}
	for _, value := range reply.expectedContent {
		if !bytes.Contains(raw, []byte(value)) {
			t.Error("model request omitted an expected source")
			return false
		}
	}
	for _, value := range reply.withheldContent {
		if bytes.Contains(raw, []byte(value)) {
			t.Error("model request exposed a private source binding")
			return false
		}
	}
	return true
}

func darwinRouteResponseEvents(id, proposal string) []map[string]any {
	return []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": id}},
		{"type": "response.output_item.done", "item": map[string]any{"type": "message", "role": "assistant", "id": "fixture-proposal",
			"content": []map[string]string{{"type": "output_text", "text": proposal}}}},
		{"type": "response.completed", "response": map[string]any{"id": id,
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 2, "total_tokens": 7,
				"input_tokens_details": map[string]int{"cached_tokens": 2, "cache_write_tokens": 1}}}},
	}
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
