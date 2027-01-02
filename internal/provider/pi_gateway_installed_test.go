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
	var effort atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherRequests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer other.Close()
	var rejectRoute, read, returned, withMembers atomic.Bool
	var question atomic.Int32
	questions := []string{
		`{"method":"select","question":"文件格式","options":[{"label":"CSV","impact":"方便导入","recommended_reason":"表格默认"},{"label":"JSON"}]}`,
		`{"method":"confirm","question":"保留表头吗？"}`,
		`{"method":"input","question":"文件名称"}`,
		`{"method":"editor","question":"补充说明"}`,
	}
	replies := []string{"CSV，带日期", "否，使用原值", "每月统计", "首行摘要\n第二行数据"}
	calls := append([]string{`{}`, strings.Replace(questions[0], `"impact"`, `"Impact"`, 1)}, questions...)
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
			Effort   string `json:"reasoning_effort"`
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
		effort.Store(req.Effort)
		content := "固定本机回执"
		var delta any
		finish := "stop"
		n := int(question.Load())
		hasQuestion, hasMembers := false, false
		for _, raw := range req.Tools {
			var tool struct {
				Function struct {
					Name, Description string
					Parameters        struct {
						Type                 string
						Properties           map[string]any
						Required             []string
						AdditionalProperties *bool
					}
				}
			}
			_ = json.Unmarshal(raw, &tool)
			if tool.Function.Name == "aw_ask_user" {
				hasQuestion = true
				p := tool.Function.Parameters
				if tool.Function.Description != "" || p.Type != "object" || len(p.Properties) != 0 || len(p.Required) != 0 || p.AdditionalProperties != nil && !*p.AdditionalProperties {
					t.Error("Pi 提问目录应只声明名称和可传参的空对象")
				}
			}
			hasMembers = hasMembers || tool.Function.Name == "mcp__aw_member__list_members"
			if strings.HasPrefix(tool.Function.Name, "mcp__aw_member__") && tool.Function.Name != "mcp__aw_member__list_members" {
				t.Error("模型看到了未下发的成员工具")
			}
		}
		if hasQuestion != (n > 0) || hasMembers != (n > 0 && withMembers.Load()) {
			t.Errorf("unexpected Pi question availability: %t, members %t, step %d", hasQuestion, hasMembers, n)
		}
		if n == 0 && strings.Contains(string(req.Messages), "aw_ask_user") {
			t.Error("禁用提问时仍有提问提示")
		}
		if n > 0 && hasQuestion {
			var messages []struct {
				Role    string
				Content json.RawMessage
			}
			var text string
			switch {
			case json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0:
				t.Error("Pi 模型请求缺少消息")
			case n == 1:
				system := string(messages[0].Content)
				if messages[0].Role != "system" || !strings.Contains(system, "aw_ask_user") || !strings.Contains(system, "{}") || strings.Contains(system, "recommended_reason") || strings.Contains(system, "propose_task_decision") {
					t.Error("Pi 首次请求应只说明空调用可读取提问用法")
				}
			case messages[len(messages)-1].Role != "tool" || json.Unmarshal(messages[len(messages)-1].Content, &text) != nil:
				t.Errorf("missing Pi tool reply at step %d", n)
			case n == 2:
				checkPiQuestionGuide(t, state, text)
			case n == 3:
				if text == "" || text == replies[0] {
					t.Error("Pi 未拒绝含错误字段名的选项")
				}
			case n > len(calls)+1 || text != replies[n-4]:
				t.Errorf("wrong Pi tool reply at step %d", n)
			}
			if n <= len(calls) {
				finish = "tool_calls"
				delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("fixture-choice-%d", n), "type": "function", "function": map[string]any{"name": "aw_ask_user", "arguments": calls[n-1]}}}}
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
		t.Logf("local model=%s effort=%s tools=%d schema=%s finish=%s", req.Model, req.Effort, len(req.Tools), req.Format.Type, finish)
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
		"auth.json":     `{"gateway":{"type":"api_key","key":"offline-only"},"other":{"type":"api_key","key":"other-offline"}}`,
		"settings.json": `{"defaultProvider":"gateway","defaultModel":"group/deepseek"}`,
		"models.json":   fmt.Sprintf(`{"providers":{"other":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"gateway/group/deepseek"}]},"gateway":{"baseUrl":%q,"api":"openai-completions","models":[{"id":"group/deepseek","contextWindow":128000,"reasoning":true,"compat":{"supportsDeveloperRole":false},"thinkingLevelMap":{"low":"low","medium":null,"high":"high"}},{"id":"group/second","contextWindow":128000}]}}}`, other.URL+"/v1", server.URL+"/v1"),
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(home, "models.json"), 0644); err != nil {
		t.Fatal(err)
	}
	p := testRegistry(t, map[string]string{"pi": canonicalPath(executable), "codex": filepath.Join(home, "missing-codex")}, state)
	defer p.Close()
	r := p
	selected := domain.ConnectionModel{Provider: "gateway", Model: "group/deepseek"}
	status, err := p.ProbeProvider(t.Context(), "pi")
	if err != nil || status.Account != domain.AccountLoggedIn || status.Connection.ResolvedModel != selected || status.Connection.DefaultModel != selected || len(status.Connection.Candidates) != 3 || !status.Connection.Candidates[0].LocalHTTP || requests.Load() != 0 || handshakes.Load() != 0 {
		t.Fatalf("discovery %s, %s, candidates=%v, requests=%d: %v", status.Account, status.Evidence, status.Connection.Candidates, requests.Load(), err)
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
		if err != nil || reply.State != domain.RunSucceeded || reply.Provider == nil || reply.Provider.Connection.ResolvedModel.Provider != "gateway" || reply.Provider.Connection.ResolvedModel.Model != model || reply.Provider.Outcome != domain.ModelResponse || !text || reply.Text != "固定本机回执" {
			t.Fatalf("model=%s state=%s reason=%q activity=%t error=%v", model, reply.State, reply.Reason, text, err)
		}
		if req.SessionID == "gateway-native" && (!activity || !returned.Load()) {
			t.Fatalf("activity=%t read=%t", activity, returned.Load())
		}
		t.Logf("receipt=%s/%s observed=%v", reply.Provider.Connection.ResolvedModel.Provider, reply.Provider.Connection.ResolvedModel.Model, reply.Provider.ObservedAt)
	}
	req := domain.RunRequest{ProviderID: "pi", SessionID: "gateway-ordinary", Prompt: "固定请求", CWD: work}
	run(t, req, "group/deepseek")
	t.Run("default-model-thinking", func(t *testing.T) {
		thinking := req
		thinking.SessionID, thinking.ThinkingLevel = "gateway-thinking", "low"
		run(t, thinking, "group/deepseek")
		if got := effort.Load(); got != "low" {
			t.Fatalf("reasoning_effort=%v, want low", got)
		}
		thinking.SessionID, thinking.ThinkingLevel = "gateway-unsupported", "medium"
		before := requests.Load()
		reply, err := p.Run(t.Context(), thinking, nil)
		if !errors.Is(err, domain.PreconditionFailed) || reply.State != domain.RunNotStarted || reply.AcceptedAt != nil || requests.Load() != before {
			t.Fatalf("unsupported thinking level: state=%s err=%v requests=%d effort=%v", reply.State, err, requests.Load()-before, effort.Load())
		}
	})
	t.Run("protected-login", func(t *testing.T) {
		bound := req
		bound.SessionID = "gateway-bound"
		bound.Boundary = &domain.RunBoundary{DataDir: state, ProjectWorkDir: work, ProtectedHomes: []string{home}}
		before := requests.Load()
		run(t, bound, "group/deepseek")
		if requests.Load() != before+1 {
			t.Fatal("受限登录未按原模型执行一次")
		}
	})
	req.Model, req.SessionID = "group/deepseek", "gateway-bare-slash"
	run(t, req, "group/deepseek")
	router := NewMessageRouter(r.MachineModels())
	proposal, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t))
	if err != nil || proposal.Intent != routeproposal.Discuss || structured.Load() != 1 {
		t.Fatalf("route=%s requests=%d err=%v", proposal.Intent, structured.Load(), err)
	}
	if result := r.ConnectionObservation(status); result == nil || result.Reason != "" || result.ObservedAt.IsZero() {
		t.Fatal("missing verified route result")
	}
	rejectRoute.Store(true)
	if _, err := router.ProposeMessageRoute(t.Context(), fixtureRouteRequest(t)); !errors.Is(err, routeproposal.ErrUnsupported) || structured.Load() != 2 {
		t.Fatalf("unsupported route requests=%d err=%v", structured.Load(), err)
	}
	if result := r.ConnectionObservation(status); result == nil || result.Reason != piStructuredUnavailable.Message {
		t.Fatalf("missing route rejection: %+v", result)
	}
	req.Model, req.SessionID = "gateway/group/second", "gateway-override"
	run(t, req, "group/second")
	t.Run("native", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(work, "source.txt"), []byte("synthetic-native-content"), 0600); err != nil {
			t.Fatal(err)
		}
		req.Model, req.SessionID = "gateway/group/deepseek", "gateway-native"
		read.Store(true)
		run(t, req, "group/deepseek")
	})
	runQuestions := func(t *testing.T, runReq domain.RunRequest) {
		withMembers.Store(runReq.MCPURL != "")
		question.Store(1)
		opened, claimed, closed := 0, 0, 0
		var session string
		var recorded []domain.NativeReplyState
		runReq.OpenQuestion = func(ctx context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
			if session == "" || q.NativeSessionID != session || opened >= len(questions) || !strings.Contains(questions[opened], q.Text) {
				t.Error("Pi 发出了预期之外的问题")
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
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "固定本机回执" || opened != len(questions) || claimed != opened || closed != opened || !slices.Equal(want, recorded) || int(rounds) != len(calls)+2 {
			t.Fatalf("state=%s err=%v calls=%d opened=%d claimed=%d closed=%d progress=%v", receipt.State, err, rounds-1, opened, claimed, closed, recorded)
		}
		t.Logf("calls=%d opened=%d claimed=%d closed=%d progress=%v", rounds-1, opened, claimed, closed, recorded)
	}
	t.Run("questions-without-mcp", func(t *testing.T) {
		runReq := req
		runReq.SessionID = "pi-question-standalone"
		runQuestions(t, runReq)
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
		runReq := req
		runReq.MCPURL, runReq.MCPToken, runReq.ClaimToken = mcp.URL+domain.MemberMCPPath, claim, claim
		runReq.SessionID = "pi-question"
		runQuestions(t, runReq)
	})
	if handshakes.Load() != structured.Load() {
		t.Fatalf("structured requests=%d handshake=%d", structured.Load(), handshakes.Load())
	}
	p.ConfigureConnection("pi", domain.ConnectionModel{Provider: "other", Model: "gateway/group/deepseek"})
	status, err = p.ProbeProvider(t.Context(), "pi")
	if err != nil || status.Connection.ResolvedModel.Provider != "other" || status.Connection.DefaultModel != selected {
		t.Fatal("ambiguous provider setup failed")
	}
	before := requests.Load()
	req = domain.RunRequest{ProviderID: "pi", SessionID: "gateway-qualified", Prompt: "固定请求", CWD: work, Model: "gateway/group/deepseek"}
	run(t, req, "group/deepseek")
	if otherRequests.Load() != 0 || requests.Load() != before+1 {
		t.Fatal("qualified choice sent to bare ID on another provider")
	}
	prior := requests.Load()
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	if reply, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil }); err == nil || reply.State != domain.RunNotStarted || requests.Load() != prior {
		t.Fatalf("changed target reached model state=%s err=%v", reply.State, err)
	}
}

func checkPiQuestionGuide(t *testing.T, root, text string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "pi-*", "aw_ask_user.md"))
	if err != nil || len(files) != 1 {
		t.Errorf("提问扩展缺少独立用法文件 %v", err)
		return
	}
	data, err := os.ReadFile(files[0])
	if err != nil || text != string(data) {
		t.Errorf("空调用应只返回提问用法文件的内容 %v", err)
	}
	for _, word := range []string{"method", "question", "select", "options", "label", "impact", "recommended_reason", "confirm", "input", "editor", "secret", "permission", "propose_task_decision"} {
		if !strings.Contains(text, word) {
			t.Errorf("提问用法缺少 %q", word)
		}
	}
}
