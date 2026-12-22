//go:build darwin || linux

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
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestDarwinInstalledPiMachineRouteAndSummary(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the installed macOS Pi test requires Seatbelt")
	}
	executable := os.Getenv("AW_MACHINE_PI_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_MACHINE_PI_EXECUTABLE to an installed Pi binary")
	}
	testInstalledPiMachineRouteAndSummary(t, executable)
}

func TestPiNativeInstalledLinuxMachineRouteAndSummary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the installed Linux Pi test requires the kernel sandbox")
	}
	executable := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if executable == "" {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("AW_TEST_NATIVE_PI_BINARY must name the installed Pi fixture")
		}
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to the installed Pi fixture")
	}
	testInstalledPiMachineRouteAndSummary(t, executable)
}

func testInstalledPiMachineRouteAndSummary(t *testing.T, executable string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	base := New(map[string]string{"pi": resolved, "codex": filepath.Join(root, "absent-codex")}, root)
	t.Cleanup(func() { _ = base.Close() })
	selected := domain.PiModel{Provider: "fixture-machine", Model: "fixture-structured"}
	auth := []byte(`{"fixture-machine":{"type":"api_key","key":"synthetic-pi-machine-key"}}`)
	authPath := filepath.Join(root, "auth.json")
	if err := os.WriteFile(authPath, auth, 0600); err != nil {
		t.Fatal(err)
	}
	originalAuth, err := os.Stat(authPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "models.json"), []byte(`{"providers":{
		"fixture-machine":{"baseUrl":"https://chatgpt.com/v1","api":"openai-completions",
		"models":[{"id":"fixture-structured","maxTokens":1024,"contextWindow":16000}]}
	}}`), 0600); err != nil {
		t.Fatal(err)
	}
	base.UsePiModel(selected)
	binding := inspectExecutable("pi", resolved)
	if binding == nil {
		t.Fatal("could not bind the installed executable")
	}
	binding.selection.Transport, binding.selection.ExecutableIdentity = "rpc", binding.identity("")
	binding.piAccount = piAccountBinding{model: selected, source: root}
	binding.accountReady = true
	base.rememberExecutable(binding)
	r, err := NewRegistry(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	const firstRouteSource = "fixture-first-routing-source"
	const secondRouteSource = "fixture-second-routing-source"
	var posts atomic.Int32
	unfinished := make(chan struct{})
	cert, ca := piMachineFixtureTLS(t)
	chain, rest := pem.Decode(ca)
	if chain == nil || chain.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatal("synthetic upstream CA is malformed")
	}
	cert.Certificate = append(cert.Certificate, chain.Bytes)
	model := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		var body struct {
			Model          string
			Tools          []json.RawMessage
			ResponseFormat struct {
				Type       string
				JSONSchema struct {
					Strict bool
					Schema struct {
						Properties           map[string]json.RawMessage
						AdditionalProperties *bool
					}
				} `json:"json_schema"`
			} `json:"response_format"`
		}
		raw, err := io.ReadAll(io.LimitReader(req.Body, 256<<10))
		if err != nil || json.Unmarshal(raw, &body) != nil {
			t.Error("unable to decode synthetic Pi request")
			http.Error(w, "invalid synthetic request", http.StatusBadRequest)
			return
		}
		shape := body.ResponseFormat.JSONSchema
		if req.Header.Get("Authorization") != "Bearer synthetic-pi-machine-key" || req.URL.Path != "/v1/chat/completions" ||
			body.Model != selected.Model || len(body.Tools) != 0 || body.ResponseFormat.Type != "json_schema" || !shape.Strict ||
			shape.Schema.AdditionalProperties == nil || *shape.Schema.AdditionalProperties {
			t.Error("Pi did not send a bound tool-free strict JSON request")
			http.Error(w, "invalid fixture authority", http.StatusBadRequest)
			return
		}
		x := posts.Add(1)
		if x == 1 && (!bytes.Contains(raw, []byte(firstRouteSource)) || bytes.Contains(raw, []byte(secondRouteSource))) ||
			x == 2 && (!bytes.Contains(raw, []byte(secondRouteSource)) || bytes.Contains(raw, []byte(firstRouteSource))) {
			t.Error("the Pi model request received material from another routing request")
			http.Error(w, "invalid source projection", http.StatusBadRequest)
			return
		}
		reply := routeFixtureProposal
		expected := "action"
		if x >= 3 {
			reply, expected = summaryFixtureProposal, "claims"
			if bytes.Contains(raw, []byte("private-pi-")) || !bytes.Contains(raw, []byte("合成原文")) {
				t.Error("model summary received the wrong source projection")
			}
		}
		if x == 2 {
			reply = strings.TrimSuffix(reply, "}") + `,"filesystem_grant":true}`
		}
		if shape.Schema.Properties[expected] == nil || (x <= 2 && shape.Schema.Properties["supplemental_requirement"] == nil) {
			t.Error("the wrong purpose-specific schema was used")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if x == 4 {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			close(unfinished)
			<-req.Context().Done()
			return
		}
		for _, choice := range []any{
			map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": reply}},
			map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"},
		} {
			frame, _ := json.Marshal(map[string]any{"id": "fixture-machine-reply", "object": "chat.completion.chunk",
				"created": 1, "model": selected.Model, "choices": []any{choice}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	model.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	model.StartTLS()
	defer model.Close()
	gateway := r.machineModels(piMachineOptions{modelCA: ca, dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "chatgpt.com:443" {
			t.Error("unexpected machine inference destination")
			return nil, domain.Forbidden
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", model.Listener.Addr().String())
	}})
	if _, err := bindPiMachinePlan(binding); err != nil {
		t.Fatalf("synthetic Pi model could not be bound: %v", err)
	}
	run := gateway.run
	gateway.run = func(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
		receipt, err := run(ctx, req)
		t.Logf("machine reply state=%s, provider=%s, fixture posts=%d, err=%v", receipt.state, receipt.provider, posts.Load(), err)
		return receipt, err
	}
	router := NewMessageRouter(gateway)
	route := func(marker string) routeproposal.Request {
		t.Helper()
		req, err := routeproposal.Build(routeproposal.Input{
			Message: "只讨论下一步。保留原有测试。 " + marker,
			Project: routeproposal.Project{Name: "合成项目"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	got, err := router.ProposeMessageRoute(t.Context(), route(firstRouteSource))
	if err != nil || got.Intent != routeproposal.Discuss || got.Requirement == nil || got.Requirement.Quote != "保留原有测试" {
		t.Fatalf("valid Pi route did not bind: %+v, %v", got, err)
	}
	worker := r.protectedRoutes.worker
	if worker == nil || worker.uses != 1 || worker.key.provider != "pi" {
		t.Fatal("the first route did not leave a verified Pi process in the routing pool")
	}
	invalid, err := router.ProposeMessageRoute(t.Context(), route(secondRouteSource))
	if !errors.Is(err, routeproposal.ErrInvalidProposal) || invalid.Intent != "" {
		t.Fatalf("Pi route accepted an extra field: %+v, %v", invalid, err)
	}
	if r.protectedRoutes.worker != worker || worker.uses != 2 {
		t.Fatal("the second route did not reuse the original Pi process")
	}
	t.Logf("Pi routing reused one process for two tool-free model requests with different inputs")

	summary := NewSummaryModel(gateway)
	scope := domain.Scope{ProjectID: "private-pi-project", ChannelID: "private-pi-channel"}
	snapshot := contextpack.SummarySnapshot{Scope: scope, SessionID: "private-pi-session", Generation: "g1",
		ContextRevision: "c1", AuthorityRevision: "a1"}
	sources := []contextpack.SummaryEvidence{
		{Message: domain.Message{Scope: scope, ID: "private-pi-source", Sequence: 8, SourceKind: domain.SourceUser, Content: "合成原文"}},
	}
	manifest, err := contextpack.PrepareSummary(snapshot, sources)
	if err != nil {
		t.Fatal(err)
	}
	var process domain.ProcessIdentity
	receipt, err := summary.SummarizeWithLaunch(t.Context(), manifest.ModelInput(), func(event domain.ProviderEvent) error {
		process = *event.Process
		state, err := r.Inspect(t.Context(), process)
		if err != nil || state != domain.ProcessMatching {
			return fmt.Errorf("summary launch state=%s: %v", state, err)
		}
		return nil
	})
	if err != nil || receipt.State != domain.CompactionCompleted || receipt.ProviderID != "pi" ||
		receipt.Model != "fixture-machine/fixture-structured" || contextpack.ValidateSummaryModelOutput(receipt.Proposal) != nil {
		t.Fatalf("Pi summary failed: %+v, %v", receipt, err)
	}
	if process == worker.wire.identity {
		t.Fatal("summary used the independent routing process")
	}
	if state, err := r.Inspect(t.Context(), receipt.Process); err != nil || state != domain.ProcessAbsent || receipt.Process != process {
		t.Fatalf("summary did not return the gated group's exit: %s %v", state, err)
	}
	bound, err := manifest.BindProposal(receipt.Proposal)
	if err != nil || bound.CoverageAnchor.ID != sources[0].Message.ID {
		t.Fatalf("Pi summary did not bind to the original sources: %+v, %v", bound, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		receipt SummaryModelResult
		err     error
	}
	done := make(chan result, 1)
	go func() {
		receipt, err := summary.Summarize(ctx, manifest.ModelInput())
		done <- result{receipt, err}
	}()
	select {
	case <-unfinished:
	case early := <-done:
		t.Fatalf("inference settled before the synthetic interruption: %+v, %v", early.receipt, early.err)
	case <-time.After(15 * time.Second):
		t.Fatal("the interrupt fixture did not receive a model request")
	}
	cancel()
	outcome := <-done
	if outcome.receipt.State != domain.CompactionRequested || outcome.receipt.ProviderID != "pi" ||
		len(outcome.receipt.Proposal) != 0 || !errors.Is(outcome.err, context.Canceled) {
		t.Fatalf("interrupted Pi turn did not remain unknown: %+v, %v", outcome.receipt, outcome.err)
	}
	if posts.Load() != 4 {
		t.Fatalf("machine inference performed %d model requests, want 4", posts.Load())
	}
	if after, err := os.ReadFile(authPath); err != nil || !bytes.Equal(after, auth) {
		t.Fatal("the original Pi credentials changed")
	}
	if after, err := os.Stat(authPath); err != nil || !os.SameFile(originalAuth, after) {
		t.Fatal("the original Pi credential was replaced")
	}
	if _, err := os.Lstat(authPath + ".lock"); !os.IsNotExist(err) {
		t.Fatal("Pi tried to lock the original credential path")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if state, err := r.Inspect(t.Context(), worker.wire.identity); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("Pi routing process survived service shutdown: %s %v", state, err)
	}
}

func piMachineFixtureTLS(t *testing.T) (tls.Certificate, []byte) {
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
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Offline Pi machine fixture CA"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true,
		IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "chatgpt.com"}, DNSNames: []string{"chatgpt.com"},
		NotBefore: root.NotBefore, NotAfter: root.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})
}
