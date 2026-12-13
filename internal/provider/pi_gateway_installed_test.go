package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func TestPiNativeInstalledLocalGateway(t *testing.T) {
	executable := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if executable == "" {
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to an installed standalone Pi")
	}
	home, work, state := canonicalPath(t.TempDir()), canonicalPath(t.TempDir()), canonicalPath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", home)
	var requests, handshakes, structured, otherRequests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherRequests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer other.Close()
	var rejectRoute, read, returned atomic.Bool
	var question atomic.Int32
	questions := []string{
		`{"method":"select","question":"文件格式","options":[{"label":"CSV","impact":"方便导入","recommended_reason":"表格默认"},{"label":"JSON"}]}`,
		`{"method":"confirm","question":"保留表头吗？"}`,
		`{"method":"input","question":"文件名称"}`,
		`{"method":"editor","question":"补充说明"}`,
	}
	replies := []string{"CSV，带日期", "否，使用原值", "每月统计", "首行摘要\n第二行数据"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.RequestURI == "/v1/models" && r.Header.Get("Authorization") == "":
			handshakes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"group/deepseek","object":"model"},{"id":"group/second","object":"model"}]}`)
			return
		case r.Method == "POST" && r.RequestURI == "/v1/chat/completions" && r.Header.Get("Authorization") == "Bearer offline-only" && r.Header.Get("Proxy-Authorization") == "":
		default:
			t.Error("unexpected gateway method, target or auth")
			w.WriteHeader(400)
			return
		}
		var req struct {
			Model    string
			Tools    []json.RawMessage
			Messages json.RawMessage
			Format   struct{ Type string } `json:"response_format"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || (req.Model != "group/deepseek" && req.Model != "group/second") {
			t.Error("unexpected request model")
			w.WriteHeader(400)
			return
		}
		requests.Add(1)
		content := "固定本机回执"
		var delta any
		finish := "stop"
		n := int(question.Load())
		hasQuestion, hasMembers := false, false
		for _, raw := range req.Tools {
			var tool struct{ Function struct{ Name string } }
			_ = json.Unmarshal(raw, &tool)
			hasQuestion = hasQuestion || tool.Function.Name == "aw_ask_user"
			hasMembers = hasMembers || tool.Function.Name == "mcp__aw_member__list_members"
			if n > 0 && tool.Function.Name != "aw_ask_user" && tool.Function.Name != "mcp__aw_member__list_members" && tool.Function.Name != "read" && tool.Function.Name != "bash" {
				t.Error("unexpected extension tool")
			}
		}
		if hasQuestion != (n > 0) || hasMembers != (n > 0) {
			t.Errorf("unexpected Pi question availability: %t, step %d", hasQuestion, n)
		}
		if n > 0 && hasQuestion {
			var messages []struct {
				Role    string
				Content json.RawMessage
			}
			if n > 1 {
				var text string
				if n > len(replies)+1 || json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0 || messages[len(messages)-1].Role != "tool" || json.Unmarshal(messages[len(messages)-1].Content, &text) != nil || text != replies[n-2] {
					t.Errorf("missing Pi tool reply at step %d", n)
				}
			}
			if n <= len(questions) {
				finish = "tool_calls"
				delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("fixture-choice-%d", n), "type": "function", "function": map[string]any{"name": "aw_ask_user", "arguments": questions[n-1]}}}}
			}
			question.Add(1)
		} else if req.Format.Type != "" {
			if req.Format.Type != "json_schema" || len(req.Tools) > 0 || req.Model != "group/deepseek" {
				t.Error("unbound route")
			}
			structured.Add(1)
			if rejectRoute.Load() {
				w.WriteHeader(422)
				return
			}
			content = routeFixtureProposal
		} else if read.CompareAndSwap(true, false) {
			finish = "tool_calls"
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "fixture-read", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"source.txt"}`}}}}
		} else if strings.Contains(string(req.Messages), "synthetic-native-content") {
			returned.Store(true)
		}
		if delta == nil {
			delta = map[string]any{"role": "assistant", "content": content}
		}
		t.Logf("local model=%s tools=%d schema=%s finish=%s", req.Model, len(req.Tools), req.Format.Type, finish)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []any{map[string]any{"index": 0, "delta": delta}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
			data, _ := json.Marshal(map[string]any{"id": "offline", "object": "chat.completion.chunk", "created": 1, "model": req.Model, "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	for name, data := range map[string]string{
		"auth.json":     `{"magpie":{"type":"api_key","key":"offline-only"},"other":{"type":"api_key","key":"other-offline"}}`,
		"settings.json": `{"defaultProvider":"magpie","defaultModel":"group/deepseek"}`,
		"models.json":   fmt.Sprintf(`{"providers":{"other":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"magpie/group/deepseek"}]},"magpie":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"group/deepseek","contextWindow":128000},{"id":"group/second","contextWindow":128000}]}}}`, other.URL+"/v1", server.URL+"/v1"),
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := New(canonicalPath(executable), filepath.Join(home, "missing-codex"), state)
	defer p.Close()
	r, err := NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	selected := domain.PiModel{Provider: "magpie", Model: "group/deepseek"}
	status, err := p.ProbeProvider(t.Context(), "pi")
	if err != nil || status.Account != domain.AccountLoggedIn || status.PiResolvedModel != selected || status.PiDefaultModel != selected || len(status.PiModels) != 3 || !status.PiModels[0].LocalHTTP || requests.Load() != 0 || handshakes.Load() != 0 {
		t.Fatalf("discovery %s, %s, candidates=%v, requests=%d: %v", status.Account, status.Evidence, status.PiModels, requests.Load(), err)
	}
	run := func(t *testing.T, req domain.RunRequest, model string) {
		t.Helper()
		var text, activity bool
		reply, err := p.Run(t.Context(), req, func(e domain.ProviderEvent) error {
			if e.Activity != nil {
				text = text || e.Activity.Text != ""
				activity = activity || e.Activity.Tool != nil && e.Activity.Tool.Kind == domain.LiveRead
			}
			return nil
		})
		if err != nil || reply.State != domain.RunSucceeded || reply.Provider == nil || reply.Provider.PiModel.Provider != "magpie" || reply.Provider.PiModel.Model != model || reply.Provider.Outcome != domain.ModelResponse || !text || reply.Text != "固定本机回执" {
			t.Fatalf("model=%s state=%s reason=%q activity=%t error=%v", model, reply.State, reply.Reason, text, err)
		}
		if req.NativeScope != nil && (reply.NativeWorker == nil || !reply.NativeWorker.Drained || !activity || !returned.Load()) {
			t.Fatalf("native receipt=%t activity=%t read=%t", reply.NativeWorker != nil, activity, returned.Load())
		}
		t.Logf("receipt=%s/%s observed=%v native=%t", reply.Provider.PiModel.Provider, reply.Provider.PiModel.Model, reply.Provider.ObservedAt, req.NativeScope != nil)
	}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "gateway-ordinary", Prompt: "固定请求", CWD: work, OrdinaryKernel: true}
	run(t, req, "group/deepseek")
	req.Model, req.SessionID = "group/deepseek", "gateway-bare-slash"
	run(t, req, "group/deepseek")
	router := NewMessageRouter(r.MachineModels())
	proposal, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	if err != nil || proposal.Intent != routeproposal.Discuss || structured.Load() != 1 {
		t.Fatalf("route=%s requests=%d err=%v", proposal.Intent, structured.Load(), err)
	}
	if result := r.PiRouteObservation(status); result == nil || result.Reason != "" || result.ObservedAt.IsZero() {
		t.Fatal("missing verified route result")
	}
	rejectRoute.Store(true)
	if _, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t)); !errors.Is(err, routeproposal.ErrUnsupported) || structured.Load() != 2 {
		t.Fatalf("unsupported route requests=%d err=%v", structured.Load(), err)
	}
	if result := r.PiRouteObservation(status); result == nil || result.Reason != piStructuredUnavailable.Message {
		t.Fatalf("missing route rejection: %+v", result)
	}
	req.Model, req.SessionID = "magpie/group/second", "gateway-override"
	run(t, req, "group/second")
	t.Run("native", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(work, "source.txt"), []byte("synthetic-native-content"), 0600); err != nil {
			t.Fatal(err)
		}
		root, key, _, err := workspacefs.ResolveRoot(work)
		if err != nil {
			t.Fatal(err)
		}
		req.NativeScope = &domain.NativeExecutionScope{NodeID: "local", WorkingDir: root, Roots: []domain.NativeExecutionRoot{{GrantID: "fixture", Path: root, ResourceKey: key}}}
		req.Model, req.SessionID, req.OrdinaryKernel, req.NetworkMode = "magpie/group/deepseek", "gateway-native", false, domain.NetworkOffline
		read.Store(true)
		run(t, req, "group/deepseek")
	})
	t.Run("questions", func(t *testing.T) {
		const claim = "synthetic-pi-question-claim"
		mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != domain.MemberMCPPath || r.Header.Get("Authorization") != "Bearer "+claim {
				t.Error("unexpected question MCP binding")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writePiPromptCacheFixtureMCP(w, r)
		}))
		defer mcp.Close()
		for _, kernel := range []bool{false, true} {
			runReq := req
			runReq.MCPURL, runReq.MCPToken, runReq.ClaimToken = mcp.URL+domain.MemberMCPPath, claim, claim
			runReq.SessionID = domain.ID(fmt.Sprintf("pi-question-%t", kernel))
			if !kernel {
				runReq.NativeScope = nil
				runReq.OrdinaryKernel = true
			}
			question.Store(1)
			opened, claimed, closed := 0, 0, 0
			var session string
			var recorded []domain.NativeReplyState
			runReq.OpenQuestion = func(ctx context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
				if session == "" || q.NativeSessionID != session || opened >= len(questions) || !strings.Contains(questions[opened], q.Text) {
					return domain.NativePrompt{}, domain.Invalid
				}
				i := opened
				var answer domain.NativeAnswer
				switch i {
				case 0, 1:
					if len(q.Items) != 1 || len(q.Items[0].Options) != 2 {
						return domain.NativePrompt{}, domain.Invalid
					}
					item := q.Items[0]
					if i == 0 && (item.Kind != domain.QuestionSingle || item.Options[0].Impact != "方便导入" || item.Options[0].RecommendedReason != "表格默认") || i == 1 && item.Kind != domain.QuestionYesNo {
						return domain.NativePrompt{}, domain.Invalid
					}
					answer.Answers = []domain.QuestionAnswer{{QuestionID: item.ID, OptionIDs: []domain.ID{item.Options[i].ID}, Text: strings.Split(replies[i], "，")[1]}}
				default:
					answer.Text = replies[i]
				}
				opened++
				ready := make(chan struct{})
				close(ready)
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) { claimed++; return answer, nil }, Record: func(_ context.Context, state domain.NativeReplyState) error {
					recorded = append(recorded, state)
					return nil
				}, Close: func() { closed++ }}, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			receipt, err := p.Run(ctx, runReq, func(e domain.ProviderEvent) error {
				if e.AcceptedAt != nil {
					session = e.NativeSessionID
				}
				return nil
			})
			cancel()
			rounds := question.Swap(0)
			var want []domain.NativeReplyState
			for range questions {
				want = append(want, domain.NativeReceived, domain.NativeResumed)
			}
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "固定本机回执" || opened != len(questions) || claimed != opened || closed != opened || !slices.Equal(want, recorded) || int(rounds) != len(questions)+2 || kernel && (receipt.NativeWorker == nil || !receipt.NativeWorker.Drained) {
				t.Fatalf("native=%t state=%s err=%v calls=%d opened=%d claimed=%d closed=%d progress=%v", kernel, receipt.State, err, rounds-1, opened, claimed, closed, recorded)
			}
			t.Logf("native=%t calls=%d opened=%d claimed=%d closed=%d progress=%v", kernel, rounds-1, opened, claimed, closed, recorded)
		}
	})
	if handshakes.Load() != requests.Load() {
		t.Fatalf("model requests=%d handshake=%d", requests.Load(), handshakes.Load())
	}
	p.UsePiModel(domain.PiModel{Provider: "other", Model: "magpie/group/deepseek"})
	status, err = p.ProbeProvider(t.Context(), "pi")
	if err != nil || status.PiResolvedModel.Provider != "other" || status.PiDefaultModel != selected {
		t.Fatal("ambiguous provider setup failed")
	}
	before := requests.Load()
	req = domain.RunRequest{ProviderID: "pi", SessionID: "gateway-qualified", Prompt: "固定请求", CWD: work, OrdinaryKernel: true, Model: "magpie/group/deepseek"}
	run(t, req, "group/deepseek")
	if otherRequests.Load() != 0 || requests.Load() != before+1 {
		t.Fatal("qualified choice sent to bare ID on another provider")
	}
	prior := requests.Load()
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	req.NativeScope = nil
	if reply, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil }); err == nil || reply.State != domain.RunNotStarted || requests.Load() != prior {
		t.Fatalf("changed target reached model state=%s err=%v", reply.State, err)
	}
}
