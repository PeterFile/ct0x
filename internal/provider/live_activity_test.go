package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

func TestNativeProviderLiveActivityAndReceipt(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	p := testRegistry(t, map[string]string{"pi": fixture(t, "pi", "stream"), "codex": fixture(t, "codex", "stream")}, t.TempDir())
	for _, tc := range []struct {
		provider, toolKey, name, summary, detail, errText string
	}{
		{"pi", "call-pi", "bash", "go test", "go test ./... --token=[已脱敏]", "private result"},
		{"codex", "cmd-1", "commandExecution", "git diff", "/usr/bin/git diff -- synthetic-secret", "退出码 1"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			req := domain.RunRequest{ProviderID: tc.provider, SessionID: "native-progress-test", Prompt: "only new input", CWD: t.TempDir()}
			accepted := false
			var activity []domain.ProviderActivity
			receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
				if event.AcceptedAt != nil {
					accepted = true
				}
				if event.Activity != nil {
					if !accepted {
						t.Fatal("live reply preceded the input receipt")
					}
					activity = append(activity, *event.Activity)
				}
				return nil
			})
			tool := func(state domain.LiveToolState, summary, detail, errText string) domain.ProviderActivity {
				return domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{
					Key: tc.toolKey, Kind: domain.LiveCommand, State: state,
					LiveToolDetails: domain.LiveToolDetails{Name: tc.name, Summary: summary, Detail: detail, Error: errText},
				}}
			}
			want := []domain.ProviderActivity{
				{Phase: domain.LiveThinking, PhaseSummary: "private thought"},
				{Phase: domain.LiveResponding, Text: "答", ReplaceText: true},
				tool(domain.LiveToolRunning, tc.summary, tc.detail, ""),
				tool(domain.LiveToolRunning, "", "", ""),
				tool(domain.LiveToolFailed, "", "", tc.errText),
				{Phase: domain.LiveResponding, Text: "复"},
				{Phase: domain.LiveResponding, Text: "答复", ReplaceText: true},
			}
			if !reflect.DeepEqual(activity, want) {
				t.Fatalf("activity = %+v, want %+v", activity, want)
			}
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "答复" ||
				receipt.AcceptedAt == nil || receipt.FinishedAt == nil ||
				receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 100, CacheReadTokens: 75, OutputTokens: 6}) {
				t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
			}
		})
	}
}

func TestACPLiveActivityAndReceipt(t *testing.T) {
	t.Run("current prompt", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "tool-progress")
		var accepted bool
		var activity []domain.ProviderActivity
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.AcceptedAt != nil {
				accepted = true
			}
			if event.Activity != nil {
				if (event.Activity.Text != "") != accepted {
					t.Fatal("only the first valid text update confirms prompt acceptance")
				}
				activity = append(activity, *event.Activity)
			}
			return nil
		})
		tool := func(kind domain.LiveToolKind, state domain.LiveToolState) domain.ProviderActivity {
			phase := domain.LiveWorking
			var details domain.LiveToolDetails
			if state == domain.LiveToolPending {
				phase = ""
				details = domain.LiveToolDetails{Name: "read_file", Summary: "docs/fixture.md", Detail: "docs/fixture.md"}
			}
			return domain.ProviderActivity{Phase: phase, Tool: &domain.ProviderToolActivity{
				Key: "fixture-progress", Kind: kind, State: state, LiveToolDetails: details,
			}}
		}
		want := []domain.ProviderActivity{
			{Phase: domain.LiveThinking, PhaseSummary: "private thought"},
			tool(domain.LiveRead, domain.LiveToolPending),
			tool("", domain.LiveToolRunning),
			tool("", domain.LiveToolSucceeded),
			{Phase: domain.LiveResponding, Text: "hello "},
			{Phase: domain.LiveResponding, Text: "world"},
		}
		if !reflect.DeepEqual(activity, want) {
			gotJSON, _ := json.Marshal(activity)
			wantJSON, _ := json.Marshal(want)
			t.Fatalf("activity = %s, want %s", gotJSON, wantJSON)
		}
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "hello world" || !accepted {
			t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
		}
	})
	t.Run("post-terminal text only contributes to the receipt", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "trailing-update")
		var streamed string
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.Activity != nil {
				streamed += event.Activity.Text
			}
			return nil
		})
		if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "hello world after stop" || streamed != "hello world" {
			t.Fatalf("terminal receipt = %+v, live text = %q, err = %v", receipt, streamed, err)
		}
	})
	t.Run("callback failure leaves completion unknown", func(t *testing.T) {
		p, req := genericFixture(t, "acp", "tool-progress")
		rejected := errors.New("activity sink invalidated")
		receipt, err := p.Run(context.Background(), req, func(event domain.ProviderEvent) error {
			if event.Activity != nil {
				return rejected
			}
			return nil
		})
		if !errors.Is(err, rejected) || receipt.State != domain.RunUnknown || receipt.AcceptedAt != nil || receipt.FinishedAt != nil {
			t.Fatalf("receipt = %+v, err = %v", receipt, err)
		}
	})
}

func TestLiveActivityDoesNotLeakMCPTokenAcrossChunks(t *testing.T) {
	var streamed string
	activity := activitySink{token: "secret-token", event: func(event domain.ProviderEvent) error {
		if event.Activity.ReplaceText {
			streamed = ""
		}
		streamed += event.Activity.Text
		return nil
	}}
	for _, text := range []string{"中文sec", "ret-to", "ken末尾"} {
		if err := activity.emit(domain.ProviderActivity{Text: text}); err != nil {
			t.Fatal(err)
		}
		if len(streamed) >= len("中文s") && streamed[len("中文"):len("中文s")] == "s" {
			t.Fatalf("partial authorization appeared in %q", streamed)
		}
	}
	if streamed != "中文[已脱敏]末尾" {
		t.Fatalf("live text = %q", streamed)
	}
	if err := activity.emit(domain.ProviderActivity{Text: "最终secret-token", ReplaceText: true}); err != nil {
		t.Fatal(err)
	}
	if streamed != "最终[已脱敏]" {
		t.Fatalf("replacement text = %q", streamed)
	}
}

func TestNonInteractiveProgressPrecedesAcceptance(t *testing.T) {
	p, req := genericFixture(t, "non-interactive", "progress")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stages []domain.LivePhase
	accepted := false
	receipt, err := p.Run(ctx, req, func(event domain.ProviderEvent) error {
		if event.AcceptedAt != nil {
			accepted = true
		}
		if event.Activity == nil {
			return nil
		}
		if accepted {
			t.Error("delivery accepted before non-interactive receipt verification")
		}
		stage := event.Activity.Phase
		stages = append(stages, stage)
		if stage == domain.LiveAwaitingReceipt {
			if !awaitFixture(ctx, req.CWD, "input-received") {
				return errors.New("fixture did not receive input")
			}
			return os.WriteFile(filepath.Join(req.CWD, "release"), nil, 0600)
		}
		return nil
	})
	if want := []domain.LivePhase{domain.LiveAwaitingReceipt, domain.LiveCheckingReceipt}; !reflect.DeepEqual(stages, want) {
		t.Fatalf("live stages = %v, want %v", stages, want)
	}
	if err != nil || !accepted || receipt.AcceptedAt == nil || receipt.State != domain.RunSucceeded || receipt.Text != "reply" {
		t.Fatalf("terminal receipt = %+v, err = %v", receipt, err)
	}
}

func TestNativeToolCorrelationAndErrorSignals(t *testing.T) {
	var seen []domain.ProviderToolActivity
	sink := activitySink{cwd: t.TempDir(), event: func(e domain.ProviderEvent) error {
		if e.Activity.Tool != nil {
			seen = append(seen, *e.Activity.Tool)
		}
		return nil
	}}
	for _, raw := range []string{
		`{"type":"tool_execution_start","toolCallId":"send","toolName":"mcp__aw_member__send_message","args":{"content":"private","target":"other"}}`,
		`{"type":"tool_execution_end","toolCallId":"send","toolName":"mcp__aw_member__send_message","isError":true}`,
		`{"type":"tool_execution_end","toolCallId":"external","toolName":"mcp__other__send_message","isError":false}`,
		`{"type":"tool_execution_start","toolCallId":"read","toolName":"read","args":{"path":"config/token.pem"}}`,
	} {
		var frame piFrame
		if err := json.Unmarshal([]byte(raw), &frame); err != nil {
			t.Fatal(err)
		}
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
	}
	events := codexTurnEvents{thread: "chat", turn: "turn", activity: sink}
	for _, raw := range []string{
		`{"id":"a","type":"mcpToolCall","server":"aw_member","tool":"send_message","status":"completed","error":{"message":"private"}}`,
		`{"id":"b","type":"mcpToolCall","server":"other","tool":"send_message","status":"completed"}`,
		`{"id":"c","type":"commandExecution","status":"completed","commandActions":[{"type":"read","path":"notes.md"}]}`,
		`{"id":"d","type":"dynamicToolCall","status":"completed","success":false,"tool":"private"}`,
	} {
		params := json.RawMessage(`{"threadId":"chat","turnId":"turn","item":` + raw + `}`)
		if err := events.consume(codexFrame{Method: "item/completed", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	if err := events.consume(codexFrame{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"chat","turn":{"id":"turn","status":"completed","items":[{"id":"f","type":"mcpToolCall","server":"aw_member","tool":"send_message","status":"failed"}]}}`)}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 9 || seen[0].Key != seen[1].Key || seen[1].State != domain.LiveToolFailed || seen[1].Operation != domain.ToolSendMessage ||
		seen[2].Operation != "" || seen[2].Name != "" || seen[2].Kind != domain.LiveConnector || seen[3].Summary != "" ||
		seen[4].Operation != domain.ToolSendMessage || seen[4].State != domain.LiveToolFailed || seen[5].Operation != "" || seen[5].Name != "" ||
		seen[6].Kind != domain.LiveRead || seen[6].Summary != "notes.md" || seen[7].State != domain.LiveToolFailed || seen[7].Name != "" ||
		seen[8].Operation != domain.ToolSendMessage || seen[8].State != domain.LiveToolFailed {
		t.Fatalf("native activity = %+v", seen)
	}
}

func TestPiCommandActivityReceipt(t *testing.T) {
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	for _, tc := range []struct{ command, summary string }{
		{"cd /private/path && ls -la | head", "ls"},
		{"cd '/private && path' && head -40 private.txt && echo private", "head"},
		{"cd -- \"/private path\"; sed -n '1,3p' private.txt", "sed"},
		{"cd /private/path&&grep private file | wc -l", "grep"},
		{"/bin/zsh -lc 'cd /private && git diff -- private'", "git diff"},
		{"sleep 12", "sleep"},
		{"cd /private && unknown private && ls", ""},
		{"cd '/private && ls -la'", ""},
		{"cd /private || grep private file", ""},
		{"cd $(private) && head private", ""},
	} {
		events := coordination.NewEvents()
		sink := activitySink{event: func(event domain.ProviderEvent) error {
			events.PublishLiveActivity(scope, "turn", "member", *event.Activity)
			return nil
		}}
		args, err := json.Marshal(map[string]string{"command": tc.command})
		if err != nil {
			t.Fatal(err)
		}
		frame := piFrame{Type: "tool_execution_start", ToolName: "bash", ToolCallID: "call", Args: args}
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
		frame.Type, frame.Args, frame.IsError = "tool_execution_end", nil, new(bool)
		if err := publishPiTool(&sink, frame); err != nil {
			t.Fatal(err)
		}
		tools := events.ActivityReceipt(scope, "turn", "member", "", nil).Tools
		if len(tools) != 1 || tools[0].State != domain.LiveToolSucceeded || tools[0].Summary != tc.summary {
			t.Errorf("command %q: expected summary %q, got %+v", tc.command, tc.summary, tools)
		}
	}
}

func TestThinkingSummaryMarkdownAndTokenRedaction(t *testing.T) {
	if got := thoughtSummary("\n\n### **排查 auth 失败**  \n第二行详情"); got != "排查 auth 失败" {
		t.Fatalf("thoughtSummary markdown = %q", got)
	}
	if got := thoughtSummary("> - 检查 Bearer my-jwt-secret 和 sk-1234567890abcdef"); got != "检查 Bearer [已脱敏] 和 [已脱敏]" {
		t.Fatalf("thoughtSummary secrets = %q", got)
	}
	if got := thoughtSummary(strings.Repeat("思", 150)); utf8.RuneCountInString(got) != 120 {
		t.Fatalf("thoughtSummary cap runes = %d", utf8.RuneCountInString(got))
	}

	events := coordination.NewEvents()
	scope := domain.Scope{ProjectID: "p", ChannelID: "c"}
	sink := activitySink{
		token: "mcp-live-secret-token",
		event: func(e domain.ProviderEvent) error {
			events.PublishLiveActivity(scope, "turn", "member", *e.Activity)
			return nil
		},
	}
	if err := sink.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: "## **核对 ", Text: "never-leak"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: "mcp-live-secret-token 配置**\n后续行"}); err != nil {
		t.Fatal(err)
	}
	frames := events.LiveActivityFrames(scope, nil)
	if len(frames) != 1 || frames[0].Text != "" {
		t.Fatalf("thinking leaked to live frame: %+v", frames)
	}
	receipt := events.ActivityReceipt(scope, "turn", "member", "", nil)
	if len(receipt.Phases) != 1 || receipt.Phases[0].Summary != "核对 [已脱敏] 配置" {
		t.Fatalf("receipt phases = %+v", receipt.Phases)
	}
}

func TestMemoryProposalActivityKeepsOnlyOperation(t *testing.T) {
	var seen []domain.ProviderToolActivity
	sink := activitySink{event: func(e domain.ProviderEvent) error {
		seen = append(seen, *e.Activity.Tool)
		return nil
	}}
	args := json.RawMessage(`{"content":"仅限审核","source":"资料第 9 页"}`)
	failure := json.RawMessage(`{"message":"仅限审核，资料第 9 页"}`)
	for _, state := range []domain.LiveToolState{domain.LiveToolRunning, domain.LiveToolFailed} {
		if err := sink.connectorWithMeta("proposal", domain.MemberMCPName, "propose_memory", args, failure, state); err != nil {
			t.Fatal(err)
		}
	}
	driver := acpDriver{activity: &sink}
	if err := driver.publishTool("tool_call", json.RawMessage(`"acp"`), json.RawMessage(`"aw_member_propose_memory"`),
		nil, json.RawMessage(`"in_progress"`), nil, args, nil); err != nil {
		t.Fatal(err)
	}
	if err := driver.publishTool("tool_call_update", json.RawMessage(`"acp"`), nil, nil, json.RawMessage(`"failed"`), nil, nil, failure); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 {
		t.Fatalf("应显示两个工具各自的启动与失败，收到 %d 条活动", len(seen))
	}
	for _, tool := range seen {
		if tool.Operation != "propose_memory" || tool.LiveToolDetails != (domain.LiveToolDetails{}) {
			t.Errorf("工具 %s 的 %s 活动应只显示提议操作", tool.Key, tool.State)
		}
	}
}

func TestPlatformAndExternalConnectorDetails(t *testing.T) {
	for _, tc := range []struct {
		op   domain.ToolName
		args string
		want string
	}{
		{domain.ToolReadHistory, `{"query":"登录失败"}`, "搜索「登录失败」"},
		{domain.ToolReadHistory, `{"kind":"experience"}`, "按类型 experience"},
		{domain.ToolReadHistory, `{"after_sequence":12}`, "查看后续消息"},
		{domain.ToolReadHistory, `{"message_id":"msg-1"}`, "回读指定记录"},
		{domain.ToolReadHistory, `{"source_id":"src-1"}`, "回读指定记录"},
		{domain.ToolSearchSkills, `{"query":"playwright"}`, "搜索「playwright」"},
		{domain.ToolLoadSkill, `{"snapshot_id":"snap-1","resource":"references/api.md"}`, "references/api.md"},
		{domain.ToolLoadSkill, `{"snapshot_id":"snap-1"}`, "snap-1"},
		{domain.ToolCreateSkillDraft, `{"name":"release-check"}`, "release-check"},
		{domain.ToolCreateTask, `{"title":"修复登录态刷新"}`, "修复登录态刷新"},
		{domain.ToolCoordinateTask, `{"action":"append"}`, "追加要求"},
		{domain.ToolCoordinateTask, `{"action":"pause","correction":"先核对迁移脚本"}`, "暂停任务 · 先核对迁移脚本"},
		{domain.ToolCoordinateTask, `{"action":"resume"}`, "继续任务"},
		{domain.ToolChannelTodos, `{"action":"list"}`, "查看列表"},
		{domain.ToolChannelTodos, `{"action":"add","title":"补齐测试"}`, "添加 · 补齐测试"},
		{domain.ToolChannelTodos, `{"action":"update","title":"更新文档"}`, "更新 · 更新文档"},
		{domain.ToolSendMessage, `{"content":"第一行回复\n第二行补充"}`, "第一行回复"},
		{domain.ToolDelegateWork, `{"question":"请检查后端接口\n附上下文"}`, "请检查后端接口"},
		{domain.ToolHandbackWork, `{"report":"已验证通过\n无遗留问题"}`, "已验证通过"},
		{domain.ToolProposeTaskDecision, `{"question":"是否切换默认端口"}`, "是否切换默认端口"},
		{domain.ToolProposeTaskDecision, `{"items":[{"text":"确认发布窗口"}]}`, "确认发布窗口"},
		{domain.ToolPublishRunExplanation, `{"text":"已完成回归检查\n详情略"}`, "已完成回归检查"},
		{domain.ToolCreateMember, `{"name":"测试助手"}`, "测试助手"},
		{domain.ToolReadAttachment, `{"attachment_id":"att-42"}`, "att-42"},
	} {
		if got := platformToolDetail(tc.op, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("platformToolDetail(%s, %s) = %q, want %q", tc.op, tc.args, got, tc.want)
		}
	}

	for _, tc := range []struct {
		server, name, args, want string
	}{
		{"github", "list_issues", `{}`, "github/list_issues"},
		{"playwright", "navigate", `{"url":"https://example.com/docs"}`, "playwright/navigate · https://example.com/docs"},
		{"github", "search_code", `{"query":"traceErrorText"}`, "github/search_code · traceErrorText"},
		{"fs", "read", `{"path":"config/.env"}`, "fs/read"},
		{"http", "fetch", `{"url":"https://user:pass@example.com/private"}`, "http/fetch"},
		{"http", "fetch", `{"query":"Authorization: Bearer secret123"}`, "http/fetch"},
	} {
		if got := connectorToolDetail(tc.server, tc.name, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("connectorToolDetail(%q, %q, %s) = %q, want %q", tc.server, tc.name, tc.args, got, tc.want)
		}
	}
}

func TestShellCommandDetailSecretRedaction(t *testing.T) {
	var seen []domain.ProviderToolActivity
	sink := activitySink{
		token: "mcp-bound-secret",
		event: func(e domain.ProviderEvent) error {
			if e.Activity.Tool != nil {
				seen = append(seen, *e.Activity.Tool)
			}
			return nil
		},
	}
	for _, tc := range []struct {
		command string
		want    string
	}{
		{
			`/bin/zsh -lc 'curl -H "Authorization: Bearer live-jwt-999" https://api.example.com'`,
			`curl -H "Authorization: [已脱敏]" https://api.example.com`,
		},
		{
			"OPENAI_API_KEY=sk-1234567890abcdef go test ./...",
			"OPENAI_API_KEY=[已脱敏] go test ./...",
		},
		{
			"echo ghp_1234567890abcdef && echo mcp-bound-secret",
			"echo [已脱敏] && echo [已脱敏]",
		},
		{
			"\n  go test ./internal/...\n  go vet ./...",
			"go test ./internal/...",
		},
	} {
		seen = nil
		if err := sink.tool("cmd", domain.LiveCommand, domain.LiveToolRunning, domain.LiveToolDetails{
			Name:    "bash",
			Summary: commandActivitySummary(tc.command),
			Detail:  traceCommandDetail(tc.command),
		}); err != nil {
			t.Fatal(err)
		}
		if len(seen) != 1 || seen[0].Detail != tc.want {
			t.Fatalf("command %q -> %+v, want detail %q", tc.command, seen, tc.want)
		}
	}
}

func TestProviderStepDetailsAcrossClaudeCodexPiACP(t *testing.T) {
	cwd := t.TempDir()
	t.Run("claude", func(t *testing.T) {
		var acts []domain.ProviderActivity
		sink := activitySink{
			cwd:   cwd,
			token: "claude-secret",
			event: func(e domain.ProviderEvent) error {
				if e.Activity != nil {
					acts = append(acts, *e.Activity)
				}
				return nil
			},
		}
		conn := claudeConnection{activity: &sink}
		assistantFrame := claudeFrame{
			Type: "assistant",
			Message: json.RawMessage(`{"content":[
				{"type":"thinking","thinking":"## **核对 claude-secret 配置**\n次要信息"},
				{"type":"tool_use","id":"t1","name":"Grep","input":{"pattern":"LiveThinking","path":"` + cwd + `/internal/provider"}},
				{"type":"tool_use","id":"t2","name":"mcp__aw_member__read_history","input":{"query":"回执"}},
				{"type":"tool_use","id":"t3","name":"mcp__github__list_issues","input":{"query":"trace"}},
				{"type":"tool_use","id":"t4","name":"Bash","input":{"command":"go test ./..."}}
			]}`),
		}
		if err := conn.handleAssistant(assistantFrame); err != nil {
			t.Fatal(err)
		}
		resultFrame := claudeFrame{
			Type: "user",
			Message: json.RawMessage(`{"content":[
				{"type":"tool_result","tool_use_id":"t3","is_error":true,"content":[{"type":"text","text":"rate limit with claude-secret"}]},
				{"type":"tool_result","tool_use_id":"t4","is_error":true,"content":"FAIL: exit status 1"}
			]}`),
		}
		if err := conn.handleUserToolResults(resultFrame); err != nil {
			t.Fatal(err)
		}
		if len(acts) != 7 {
			t.Fatalf("claude acts len=%d: %+v", len(acts), acts)
		}
		if acts[0].Phase != domain.LiveThinking || acts[0].PhaseSummary != "核对 [已脱敏] 配置" {
			t.Fatalf("claude thinking = %+v", acts[0])
		}
		if acts[1].Tool.Detail != "LiveThinking · internal/provider" {
			t.Fatalf("claude grep = %+v", acts[1].Tool)
		}
		if acts[2].Tool.Operation != domain.ToolReadHistory || acts[2].Tool.Detail != "搜索「回执」" {
			t.Fatalf("claude aw_member = %+v", acts[2].Tool)
		}
		if acts[3].Tool.Operation != "" || acts[3].Tool.Name != "" || acts[3].Tool.Detail != "github/list_issues · trace" {
			t.Fatalf("claude external mcp start = %+v", acts[3].Tool)
		}
		if acts[4].Tool.Detail != "go test ./..." {
			t.Fatalf("claude bash start = %+v", acts[4].Tool)
		}
		if acts[5].Tool.State != domain.LiveToolFailed || acts[5].Tool.Error != "rate limit with [已脱敏]" {
			t.Fatalf("claude external mcp fail = %+v", acts[5].Tool)
		}
		if acts[6].Tool.State != domain.LiveToolFailed || acts[6].Tool.Error != "FAIL: exit status 1" {
			t.Fatalf("claude bash fail = %+v", acts[6].Tool)
		}
	})

	t.Run("codex", func(t *testing.T) {
		var acts []domain.ProviderActivity
		sink := activitySink{
			cwd: cwd,
			event: func(e domain.ProviderEvent) error {
				if e.Activity != nil {
					acts = append(acts, *e.Activity)
				}
				return nil
			},
		}
		events := codexTurnEvents{thread: "th", turn: "t1", activity: sink}
		for _, frame := range []codexFrame{
			{Method: "item/completed", Params: json.RawMessage(`{"threadId":"th","turnId":"t1","item":{"id":"r1","type":"reasoning","summary":["**检查回执结构**","细节"]}}`)},
			{Method: "item/completed", Params: json.RawMessage(`{"threadId":"th","turnId":"t1","item":{"id":"fc1","type":"fileChange","status":"completed","changes":[{"path":"a.go"},{"path":"b.go"},{"path":"c.go"}]}}`)},
			{Method: "item/completed", Params: json.RawMessage(`{"threadId":"th","turnId":"t1","item":{"id":"m1","type":"mcpToolCall","server":"aw_member","tool":"create_task","status":"completed","arguments":{"title":"补齐追踪细节"}}}`)},
			{Method: "item/completed", Params: json.RawMessage(`{"threadId":"th","turnId":"t1","item":{"id":"d1","type":"dynamicToolCall","status":"failed","error":{"message":"tool crashed"}}}`)},
		} {
			if err := events.consume(frame); err != nil {
				t.Fatal(err)
			}
		}
		if len(acts) != 5 {
			t.Fatalf("codex acts len=%d: %+v", len(acts), acts)
		}
		if acts[0].Phase != domain.LiveThinking || acts[0].PhaseSummary != "检查回执结构" || acts[1].Phase != domain.LiveWorking {
			t.Fatalf("codex reasoning = %+v, %+v", acts[0], acts[1])
		}
		if acts[2].Tool.Detail != "a.go, b.go 等 3 个文件" {
			t.Fatalf("codex multi-file change = %+v", acts[2].Tool)
		}
		if acts[3].Tool.Operation != domain.ToolCreateTask || acts[3].Tool.Detail != "补齐追踪细节" {
			t.Fatalf("codex mcpToolCall = %+v", acts[3].Tool)
		}
		if acts[4].Tool.State != domain.LiveToolFailed || acts[4].Tool.Error != "tool crashed" {
			t.Fatalf("codex dynamicToolCall = %+v", acts[4].Tool)
		}
	})

	t.Run("pi", func(t *testing.T) {
		var seen []domain.ProviderToolActivity
		sink := activitySink{
			cwd: cwd,
			event: func(e domain.ProviderEvent) error {
				if e.Activity.Tool != nil {
					seen = append(seen, *e.Activity.Tool)
				}
				return nil
			},
		}
		for _, raw := range []string{
			`{"type":"tool_execution_start","toolCallId":"g1","toolName":"grep","args":{"pattern":"LiveToolDetails","path":"internal/domain"}}`,
			`{"type":"tool_execution_start","toolCallId":"m1","toolName":"mcp__playwright__navigate","args":{"url":"https://example.com"}}`,
			`{"type":"tool_execution_end","toolCallId":"m1","toolName":"mcp__playwright__navigate","isError":true,"result":{"content":[{"type":"text","text":"navigation timeout"}]}}`,
		} {
			var frame piFrame
			if err := json.Unmarshal([]byte(raw), &frame); err != nil {
				t.Fatal(err)
			}
			if err := publishPiTool(&sink, frame); err != nil {
				t.Fatal(err)
			}
		}
		if len(seen) != 3 {
			t.Fatalf("pi tools = %+v", seen)
		}
		if seen[0].Detail != "LiveToolDetails · internal/domain" {
			t.Fatalf("pi grep = %+v", seen[0])
		}
		if seen[1].Detail != "playwright/navigate · https://example.com" {
			t.Fatalf("pi connector start = %+v", seen[1])
		}
		if seen[2].State != domain.LiveToolFailed || seen[2].Error != "navigation timeout" {
			t.Fatalf("pi connector fail = %+v", seen[2])
		}
	})

	t.Run("acp", func(t *testing.T) {
		var seen []domain.ProviderToolActivity
		drv := acpDriver{
			activity: &activitySink{
				cwd: cwd,
				event: func(e domain.ProviderEvent) error {
					if e.Activity.Tool != nil {
						seen = append(seen, *e.Activity.Tool)
					}
					return nil
				},
			},
		}
		if err := drv.publishTool("tool_call", json.RawMessage(`"c1"`), json.RawMessage(`"exec"`), json.RawMessage(`"execute"`), json.RawMessage(`"in_progress"`), nil, json.RawMessage(`{"command":"go vet ./..."}`), nil); err != nil {
			t.Fatal(err)
		}
		if err := drv.publishTool("tool_call_update", json.RawMessage(`"c1"`), nil, nil, json.RawMessage(`"failed"`), nil, nil, json.RawMessage(`[{"type":"content","content":{"type":"text","text":"vet failed"}}]`)); err != nil {
			t.Fatal(err)
		}
		if len(seen) != 2 || seen[0].Detail != "go vet ./..." || seen[1].State != domain.LiveToolFailed || seen[1].Error != "vet failed" {
			t.Fatalf("acp tools = %+v", seen)
		}
	})
}
