package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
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

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestDarwinInstalledPiMachineRouteAndSummary(t *testing.T) {
	executable := os.Getenv("AW_MACHINE_PI_EXECUTABLE")
	if executable == "" {
		t.Skip("set AW_MACHINE_PI_EXECUTABLE to an installed Pi binary")
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	base := New(resolved, filepath.Join(root, "absent-codex"), root)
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
	var posts atomic.Int32
	cert, ca := darwinRouteFixtureTLS(t)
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
		reply := routeFixtureProposal
		expected := "intent"
		if x >= 3 {
			reply, expected = summaryFixtureProposal, "claims"
			if bytes.Contains(raw, []byte("private-pi-")) || !bytes.Contains(raw, []byte("合成原文")) {
				t.Error("model summary received the wrong source projection")
			}
		}
		if x == 2 {
			reply = strings.TrimSuffix(reply, "}") + `,"filesystem_grant":true}`
		}
		if shape.Schema.Properties[expected] == nil {
			t.Error("the wrong purpose-specific schema was used")
		}
		w.Header().Set("Content-Type", "text/event-stream")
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
	got, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	if err != nil || got.Intent != routeproposal.Discuss || got.Acceptance == nil || got.Acceptance.Quote != "全部回归检查通过" {
		t.Fatalf("valid Pi route did not bind: %+v, %v", got, err)
	}
	invalid, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	if !errors.Is(err, routeproposal.ErrInvalidProposal) || invalid.Intent != "" {
		t.Fatalf("Pi route accepted an extra field: %+v, %v", invalid, err)
	}
	summary := NewSummaryModel(gateway)
	scope := domain.Scope{ProjectID: "private-pi-project", ChannelID: "private-pi-channel", ThreadID: "private-pi-thread"}
	snapshot := contextpack.SummarySnapshot{Scope: scope, SessionID: "private-pi-session", Generation: "g1",
		ContextRevision: "c1", AuthorityRevision: "a1"}
	sources := []contextpack.SummaryEvidence{
		{Message: domain.Message{Scope: scope, ID: "private-pi-source", Sequence: 8, SourceKind: domain.SourceUser, Content: "合成原文"}},
	}
	manifest, err := contextpack.PrepareSummary(snapshot, sources)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := summary.Summarize(t.Context(), manifest.ModelInput())
	if err != nil || receipt.State != domain.CompactionCompleted || receipt.ProviderID != "pi" ||
		receipt.Model != "fixture-machine/fixture-structured" || contextpack.ValidateSummaryModelOutput(receipt.Proposal) != nil {
		t.Fatalf("Pi summary failed: %+v, %v", receipt, err)
	}
	bound, err := manifest.BindProposal(receipt.Proposal)
	if err != nil || bound.CoverageAnchor.ID != sources[0].Message.ID {
		t.Fatalf("Pi summary did not bind to the original sources: %+v, %v", bound, err)
	}
	if posts.Load() != 3 {
		t.Fatalf("machine inference performed %d model requests, want 3", posts.Load())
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
}
