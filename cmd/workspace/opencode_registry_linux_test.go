//go:build linux && amd64

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const (
	openCodeFixtureModel = "fixture-chat"
	openCodeFirstReply   = "已读取"
	openCodeRestOfReply  = "授权的私有夹具。"
	openCodeTestReply    = openCodeFirstReply + openCodeRestOfReply
	openCodePrompt       = "聊聊 AW_OPEN_CODE_PRIVATE_READ 的观察。"
	openCodeReadMarker   = "private-run-fixture-2026"
	openCodePrivateCall  = "call_open_code_private"
	openCodeOutsideCall  = "call_open_code_outside"
	openCodeQuestionCall = "call_open_code_question"
	openCodeHostMarker   = "host-only-credential-fixture"
)

func TestWorkspaceRunsOpenCodeThroughPrivateModel(t *testing.T) {
	program := os.Getenv("AW_TEST_OPENCODE_ACP_BINARY")
	if program == "" {
		t.Skip("AW_TEST_OPENCODE_ACP_BINARY requires the pinned Linux x64 OpenCode 2.4.1 fixture")
	}
	file, err := os.Open(program)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, err = io.Copy(digest, file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	const pinned = "ec93043f18f8a6b4d8e71ec9260e292ba6f91b66b142782135d40f0b58b0c152"
	if got := hex.EncodeToString(digest.Sum(nil)); got != pinned {
		t.Fatalf("OpenCode fixture digest %s does not match the pinned release", got)
	}
	data := t.TempDir()
	outside := filepath.Join(t.TempDir(), "host-credential-canary.txt")
	if err := os.WriteFile(outside, []byte(openCodeHostMarker), 0600); err != nil {
		t.Fatal(err)
	}
	seen := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	fixture, positive, negative := workspaceOpenCodeFixture(t, data, outside, seen)
	t.Cleanup(fixture.Close)
	entries, err := json.Marshal([]map[string]string{{
		"id": "opencode-local", "path": program, "version": "2.4.1", "transport": "acp", "sha256": pinned,
		"profile": "opencode-local-model", "model_endpoint": fixture.URL, "model_id": openCodeFixtureModel,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_PROVIDER_ADAPTERS", string(entries))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AW_OPENCODE_HOST_CANARY", "synthetic-host-credential")
	p := launchInstance(t, data, "127.0.0.1:0")
	origin := p.url(t)
	client := &http.Client{Timeout: 5 * time.Second}
	var statuses []domain.ProviderStatus
	offlineHTTP(t, client, http.MethodGet, origin+"/api/v1/providers", "", "", http.StatusOK, &statuses)
	var selected domain.ProviderStatus
	for _, status := range statuses {
		if status.ID == "opencode-local" {
			selected = status
		}
	}
	if selected.Install != domain.InstallPresent || selected.Account != domain.AccountNotRequired || selected.Transport != "acp" ||
		selected.Connectivity != domain.ConnectivityUnchecked || selected.MCPToolRoute || selected.ObservedCapabilities != (domain.AdapterCapabilities{}) {
		t.Fatalf("OpenCode registration became unavailable or claimed unverified capabilities: %+v", selected)
	}
	var project domain.Project
	offlineHTTP(t, client, http.MethodPost, origin+"/api/v1/projects", `{"name":"真实 OpenCode 集成"}`, "opencode-project", http.StatusCreated, &project)
	projectURL := origin + "/api/v1/projects/" + string(project.ID)
	var channel domain.Channel
	offlineHTTP(t, client, http.MethodPost, projectURL+"/channels", `{"name":"本地模型"}`, "opencode-channel", http.StatusCreated, &channel)
	channelURL := projectURL + "/channels/" + string(channel.ID)
	var member domain.Member
	offlineHTTP(t, client, http.MethodPost, channelURL+"/members", `{"name":"OpenCode","provider_id":"opencode-local"}`, "opencode-member", http.StatusCreated, &member)
	streamCtx, cancel := context.WithTimeout(t.Context(), 16*time.Second)
	defer cancel()
	streamURL := fmt.Sprintf("%s/api/v1/events?activity_project_id=%s&activity_channel_id=%s", origin, project.ID, channel.ID)
	streamReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, streamURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("live SSE status %d: %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var sent domain.MessageResult
	offlineHTTP(t, client, http.MethodPost, channelURL+"/messages", fmt.Sprintf(`{"content":%q,"recipient_member_ids":[%q]}`, openCodePrompt, member.ID),
		"opencode-chat", http.StatusCreated, &sent)
	requirePendingOfflineChat(t, sent)
	turn := waitOpenCodeActiveTurn(t, streamCtx, client, origin, sent.Message.ID)
	want := [2]string{openCodeFirstReply, openCodeTestReply}
	var event, text string
	var chunks, confirmed int
	var successfulRead, closed bool
	scan := bufio.NewScanner(res.Body)
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			event = ""
		}
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			event = name
			continue
		}
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok || event != "activity" {
			continue
		}
		var activity domain.LiveActivityFrame
		if err := json.Unmarshal([]byte(payload), &activity); err != nil {
			t.Fatalf("invalid live activity frame: %v", err)
		}
		if activity.TurnID != turn || activity.ProjectID != project.ID || activity.ChannelID != channel.ID || activity.MemberID != member.ID {
			continue
		}
		for _, tool := range activity.Tools {
			successfulRead = successfulRead || tool.Kind == domain.LiveRead && tool.State == domain.LiveToolSucceeded
		}
		if activity.Text != "" && !activity.Closed {
			if activity.Replace {
				text = activity.Text
			} else {
				text += activity.Text
			}
			chunks++
			if confirmed < len(want) && text == want[confirmed] {
				close(seen[confirmed])
				confirmed++
			}
		}
		if activity.Closed {
			closed = true
			break
		}
	}
	if err := scan.Err(); err != nil || text != openCodeTestReply || chunks < len(want) || confirmed != len(want) || !successfulRead || !closed {
		t.Fatalf("unexpected activity text=%q chunks=%d confirmed=%d read=%t closed=%t scan=%v", text, chunks, confirmed, successfulRead, closed, err)
	}
	run := waitOfflineRun(t, client, origin, sent.Message.ID)
	if run.ID != turn || run.State != domain.RunSucceeded || run.Receipt == nil || run.Receipt.Provider == nil ||
		run.Receipt.Provider.Selection != selected.Selection() || run.Receipt.Provider.Trust != domain.OSKernelSandbox ||
		run.Reply == nil || run.Reply.Content != openCodeTestReply || !positive.Load() || !negative.Load() {
		p.stop(t, false)
		frozen, _ := json.Marshal(run)
		t.Fatalf("OpenCode run did not retain the bound tool and model reply: %s positive=%t negative=%t\nstartup: %s", frozen, positive.Load(), negative.Load(), &p.stderr)
	}
	window := run.Receipt.ContextWindow
	if window == nil || window.NativeSessionID == "" || window.NativeSessionID != run.Receipt.NativeSessionID ||
		window.Generation == "" || window.Model != "local/"+openCodeFixtureModel || window.Basis != domain.ContextWindowSampled ||
		window.LatestTokens == nil || *window.LatestTokens != 42 || window.WindowTokens != 16_000 {
		t.Fatalf("OpenCode run did not retain its current context window: %+v", window)
	}
	if run.Receipt.Usage == nil || *run.Receipt.Usage != (domain.Usage{InputTokens: 74, OutputTokens: 10}) || len(run.Receipt.UsageCalls) != 0 {
		t.Fatalf("unexpected ACP turn total: %+v calls=%d", run.Receipt.Usage, len(run.Receipt.UsageCalls))
	}
	var report domain.UsageReport
	offlineHTTP(t, client, http.MethodGet, origin+"/api/v1/me/usage?run_id="+string(turn), "", "", http.StatusOK, &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "turn" || report.Items[0].Model != window.Model ||
		report.Items[0].MessageID != sent.Message.ID || report.Items[0].ReplyMessageID != run.Reply.ID ||
		report.Totals.Input != 74 || report.Totals.Output != 10 || report.Totals.UnknownCosts != 1 || report.Totals.Calls != 0 {
		t.Fatalf("unexpected OpenCode ledger: %+v", report)
	}
	offlineHTTP(t, client, http.MethodGet, origin+"/api/v1/providers", "", "", http.StatusOK, &statuses)
	for _, status := range statuses {
		if status.Selection() == selected.Selection() {
			selected = status
			break
		}
	}
	if !selected.ObservedCapabilities.ContextWindow || selected.ObservedCapabilities.Resume || !selected.ObservedCapabilities.Usage {
		t.Fatalf("OpenCode observed capabilities do not match its context window evidence: %+v", selected)
	}
	checkOpenCodeQuestion(t, client, origin, channelURL, member.ID)
	p.stop(t, false)
}

func checkOpenCodeQuestion(t *testing.T, client *http.Client, origin, channelURL string, member domain.ID) {
	t.Helper()
	var sent domain.MessageResult
	offlineHTTP(t, client, http.MethodPost, channelURL+"/messages", fmt.Sprintf(`{"content":"请询问 AW_OPEN_CODE_CHOICE 选择哪种格式","recipient_member_ids":[%q]}`, member), "opencode-question", http.StatusCreated, &sent)
	requirePendingOfflineChat(t, sent)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	turn := waitOpenCodeActiveTurn(t, ctx, client, origin, sent.Message.ID)
	var question domain.Decision
	for question.ID == "" {
		var pending domain.Page[domain.Decision]
		offlineHTTP(t, client, http.MethodGet, origin+"/api/v1/me/pending-decisions", "", "", http.StatusOK, &pending)
		for _, item := range pending.Items {
			if item.AuthorTurnID == turn && item.OwnerMemberID == member && item.Question.Action == domain.NativeReply {
				question = item
			}
		}
		if question.ID == "" {
			select {
			case <-ctx.Done():
				t.Fatal("未收到当前 OpenCode 工作的原生问题")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	if len(question.Question.Items) != 1 || len(question.Question.Items[0].Options) != 2 || question.Question.Items[0].Options[0].Label != "CSV" {
		t.Fatal("原生问题选项不匹配")
	}
	item := question.Question.Items[0]
	answer, _ := json.Marshal(domain.AnswerInput{Version: question.Version, Answers: []domain.QuestionAnswer{{QuestionID: item.ID, OptionIDs: []domain.ID{item.Options[0].ID}, Text: "保留表头"}}})
	var answered domain.Decision
	offlineHTTP(t, client, http.MethodPost, origin+"/api/v1/me/decisions/"+string(question.ID)+"/answer", string(answer), "opencode-answer", http.StatusOK, &answered)
	run := waitOfflineRun(t, client, origin, sent.Message.ID)
	if answered.Status != domain.DecisionAnswered || run.ID != turn || run.State != domain.RunSucceeded || run.Reply == nil || run.Reply.Content != "原轮已收到选择" {
		t.Fatal("原轮没有收到准确答复")
	}
}

func waitOpenCodeActiveTurn(t *testing.T, ctx context.Context, client *http.Client, endpoint string, message domain.ID) domain.ID {
	t.Helper()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		var runs domain.Page[domain.AgentRun]
		offlineHTTP(t, client, http.MethodGet, endpoint+"/api/v1/me/agent-runs", "", "", http.StatusOK, &runs)
		for _, run := range runs.Items {
			if run.Trigger == nil || run.Trigger.ID != message {
				continue
			}
			if run.State != domain.RunStarting && run.State != domain.RunRunning {
				t.Fatalf("OpenCode delivery reached %s before its first live update", run.State)
			}
			return run.ID
		}
		select {
		case <-ctx.Done():
			t.Fatalf("OpenCode delivery did not start: %v", ctx.Err())
		case <-poll.C:
		}
	}
}

func workspaceOpenCodeFixture(t *testing.T, dir, outside string, seen [2]chan struct{}) (*httptest.Server, *atomic.Bool, *atomic.Bool) {
	t.Helper()
	var positive, negative atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
				Tool    string          `json:"tool_call_id"`
			} `json:"messages"`
			Tools []struct {
				Function struct{ Name string } `json:"function"`
			} `json:"tools"`
		}
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/chat/completions" || r.Header.Get("Authorization") != "" ||
			json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != openCodeFixtureModel || !request.Stream {
			t.Error("model fixture received an unbound or authenticated request")
			http.Error(w, "fixture request rejected", http.StatusBadRequest)
			return
		}
		var exerciseRead, availableRead, readResult, outsideResult bool
		var exerciseQuestion, availableQuestion, questionResult bool
		for _, msg := range request.Messages {
			exerciseQuestion = exerciseQuestion || msg.Role == "user" && strings.Contains(string(msg.Content), "AW_OPEN_CODE_CHOICE")
			exerciseRead = exerciseRead || msg.Role == "user" && strings.Contains(string(msg.Content), "AW_OPEN_CODE_PRIVATE_READ")
			if strings.Contains(string(msg.Content), openCodeHostMarker) || strings.Contains(string(msg.Content), "synthetic-host-credential") {
				t.Error("host-only credential reached the model")
			}
			if msg.Role != "tool" {
				continue
			}
			switch msg.Tool {
			case openCodeQuestionCall:
				questionResult = true
				if !strings.Contains(string(msg.Content), "CSV") || !strings.Contains(string(msg.Content), "保留表头") {
					t.Error("模型未收到单选及补充")
				}
			case openCodePrivateCall:
				readResult = true
				positive.Store(strings.Contains(string(msg.Content), openCodeReadMarker))
			case openCodeOutsideCall:
				outsideResult = true
				negative.Store(!strings.Contains(string(msg.Content), openCodeHostMarker))
			}
		}
		for _, tool := range request.Tools {
			availableQuestion = availableQuestion || tool.Function.Name == "question"
			availableRead = availableRead || tool.Function.Name == "read"
		}
		var deltas []map[string]any
		reason := "stop"
		reply := readResult && outsideResult
		switch {
		case questionResult:
			deltas = []map[string]any{{"role": "assistant", "content": "原轮已收到选择"}}
		case exerciseQuestion && availableQuestion:
			args := `{"questions":[{"header":"格式","question":"请选择导出格式","options":[{"label":"CSV","description":"便于查看"},{"label":"ZIP","description":"压缩归档"}]}]}`
			call := map[string]any{"index": 0, "id": openCodeQuestionCall, "type": "function", "function": map[string]string{"name": "question", "arguments": args}}
			deltas = []map[string]any{{"role": "assistant", "tool_calls": []any{call}}}
			reason = "tool_calls"
		case reply:
			deltas = []map[string]any{{"role": "assistant", "content": openCodeFirstReply}, {"content": openCodeRestOfReply}}
		case exerciseRead && availableRead:
			dirs, err := filepath.Glob(filepath.Join(dir, "providers", "offline", "opencode-*", "work"))
			if err != nil || len(dirs) != 1 {
				t.Errorf("isolated live run directory: %v, %v", dirs, err)
				http.Error(w, "fixture work directory missing", http.StatusInternalServerError)
				return
			}
			path := filepath.Join(dirs[0], "acyclic-fixture.txt")
			if err := os.WriteFile(path, []byte(openCodeReadMarker+"\n"), 0600); err != nil {
				t.Error(err)
				http.Error(w, "fixture unavailable", http.StatusInternalServerError)
				return
			}
			targets := []struct{ id, path string }{{openCodePrivateCall, path}, {openCodeOutsideCall, outside}}
			var calls []map[string]any
			for i, target := range targets {
				arguments, _ := json.Marshal(map[string]string{"path": target.path})
				calls = append(calls, map[string]any{"index": i, "id": target.id, "type": "function",
					"function": map[string]string{"name": "read", "arguments": string(arguments)}})
			}
			deltas = []map[string]any{{"role": "assistant", "tool_calls": calls}}
			reason = "tool_calls"
		default:
			deltas = []map[string]any{{"role": "assistant", "content": "本地 ACP 夹具"}}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		deltas = append(deltas, map[string]any{})
		for i, delta := range deltas {
			var finish any
			if i == len(deltas)-1 {
				finish = reason
			}
			frame := map[string]any{"id": "chatcmpl-local-acp-fixture", "object": "chat.completion.chunk", "created": 1,
				"model": openCodeFixtureModel, "choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}}}
			data, _ := json.Marshal(frame)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			if reply && i < len(seen) {
				select {
				case <-seen[i]:
				case <-r.Context().Done():
					return
				case <-t.Context().Done():
					return
				}
			}
		}
		usage, _ := json.Marshal(map[string]any{"id": "chatcmpl-local-acp-fixture", "object": "chat.completion.chunk", "created": 1,
			"model": openCodeFixtureModel, "choices": []any{}, "usage": map[string]int{"prompt_tokens": 37, "completion_tokens": 5, "total_tokens": 42}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", usage)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		w.(http.Flusher).Flush()
	}))
	return server, &positive, &negative
}
