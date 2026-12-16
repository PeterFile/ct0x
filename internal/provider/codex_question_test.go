package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const codexAskFrame = `{"id":"request-01","method":"item/tool/requestUserInput","params":{"threadId":"session","turnId":"turn","itemId":"internal-item","isBlocking":false,"questions":[{"id":"format-id","header":"选项","question":"选择格式","options":[{"label":"文本","description":"方便直接查看"},{"label":"表格","description":"方便排序"}]},{"id":"days-id","header":"区间","question":"包含周末吗","options":[{"label":"包含","description":"查询七天"},{"label":"不包含","description":"查询五天"}]}]}}`
const codexResolved = `{"method":"serverRequest/resolved","params":{"threadId":"session","requestId":"request-01"}}`
const codexCompleted = `{"method":"turn/completed","params":{"threadId":"session","turn":{"id":"turn","status":"completed"}}}`

func codexQuestionWire(t *testing.T) (*codexProtocol, *codexTurnEvents, *json.Decoder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	if err := r.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	protocol := &codexProtocol{w: &wire{ctx: ctx, input: w, incoming: make(chan json.RawMessage, 16)}}
	turn := &codexTurnEvents{thread: "session", turn: "turn", items: make(map[string]string)}
	return protocol, turn, json.NewDecoder(r)
}

func TestCodexQuestionOnlyAcceptsBoundUserInput(t *testing.T) {
	c, turn, replies := codexQuestionWire(t)
	open := func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
		t.Fatal("未绑定的问题或审批进入原生问答")
		return domain.NativePrompt{}, nil
	}
	for _, bad := range [][2]string{
		{"item/tool/requestUserInput", "item/commandExecution/requestApproval"},
		{"item/tool/requestUserInput", "item/fileChange/requestApproval"},
		{"item/tool/requestUserInput", "item/permissions/requestApproval"},
		{"session", "foreign-session"}, {`"turn"`, `"foreign-turn"`},
		{"days-id", "format-id"},
		{`"isBlocking":false`, `"autoResolutionMs":0`},
		{`"isBlocking":false`, `"autoResolutionMs":-1`},
		{`"id":"days-id"`, `"id":"days-id","isSecret":true`},
		{`"id":"days-id"`, `"id":"days-id","isSecret":"false"`},
		{`"id":"days-id"`, `"id":"days-id","options":["invalid"]`},
	} {
		var q codexQuestion
		var frame codexFrame
		if err := json.Unmarshal([]byte(strings.Replace(codexAskFrame, bad[0], bad[1], 1)), &frame); err != nil {
			t.Fatal(err)
		}
		if err := q.requestFrame(c, turn, frame, open); err != nil {
			t.Fatal(err)
		}
		var result codexFrame
		if err := replies.Decode(&result); err != nil || string(result.ID) != `"request-01"` || len(result.Error) == 0 || result.Result != nil {
			t.Fatalf("未明确拒绝 %s, %v", bad[1], err)
		}
	}
	for _, enabled := range []bool{false, true} {
		var req domain.RunRequest
		if enabled {
			req.OpenQuestion = open
		}
		args := codexAppServerArgs(req)
		if slices.Contains(args, "features.default_mode_request_user_input=true") != enabled || strings.Contains(strings.Join(args, " "), "approval_policy") || strings.Contains(strings.Join(args, " "), "sandbox") {
			t.Fatal("原生提问改变了启动权限或未绑定能力")
		}
	}
}

func TestCodexQuestionStringIDAndReceipts(t *testing.T) {
	for _, scenario := range []string{"continued", "lost", "interrupted", "foreign", "write-failed", "unknown-option"} {
		t.Run(scenario, func(t *testing.T) {
			c, turn, replies := codexQuestionWire(t)
			var q codexQuestion
			defer q.close()
			var states []domain.NativeReplyState
			var opens, closed, claims int
			open := func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
				opens++
				if len(in.Items) != 2 || in.Items[0].ID == "format-id" || in.Items[1].ID == "days-id" ||
					in.Items[0].Options[0].Impact != "方便直接查看" || in.NativeSessionID != turn.thread {
					t.Fatal("选项、会话或公开标识不符")
				}
				return domain.NativePrompt{Ready: make(chan struct{}),
					Claim: func(context.Context) (domain.NativeAnswer, error) {
						claims++
						chosen := in.Items[0].Options[1].ID
						if scenario == "unknown-option" {
							chosen = "stale"
						}
						return domain.NativeAnswer{Answers: []domain.QuestionAnswer{
							{QuestionID: in.Items[0].ID, OptionIDs: []domain.ID{chosen}, Text: "加入日期"},
							{QuestionID: in.Items[1].ID, Text: "从周三到下周三"},
						}}, nil
					},
					Record: func(ctx context.Context, state domain.NativeReplyState) error {
						states = append(states, state)
						return nil
					},
					Close: func() { closed++ },
				}, nil
			}
			var frame codexFrame
			if err := json.Unmarshal([]byte(codexAskFrame), &frame); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := q.requestFrame(c, turn, frame, open); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "write-failed" || scenario == "unknown-option" {
				if scenario == "write-failed" {
					c.w.input.Close()
				}
				if q.reply(c) == nil || claims != 1 || len(states) > 0 || q.prompt.Ready == nil {
					t.Fatal("写入失败或选项不明却显示已发送")
				}
				return
			}
			if err := q.reply(c); err != nil {
				t.Fatal(err)
			}
			var reply struct {
				ID     string
				Result struct {
					Answers map[string]map[string][]string
				}
			}
			if err := replies.Decode(&reply); err != nil || reply.ID != "request-01" || !reflect.DeepEqual(reply.Result.Answers, map[string]map[string][]string{
				"format-id": {"answers": {"表格", "加入日期"}}, "days-id": {"answers": {"从周三到下周三"}},
			}) || len(states) != 0 {
				t.Fatalf("未按原请求和原题目回填，或写入即显示接收 %v", err)
			}
			observe := func(raw string) {
				t.Helper()
				var f codexFrame
				if err := json.Unmarshal([]byte(raw), &f); err != nil {
					t.Fatal(err)
				}
				if err := turn.consume(f); err != nil {
					t.Fatal(err)
				}
				if err := q.observe(c, turn, f); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "foreign" {
				observe(strings.Replace(codexResolved, "session", "other", 1))
				observe(strings.Replace(codexResolved, "request-01", "request-02", 1))
			} else if scenario != "lost" {
				observe(codexResolved)
			}
			if len(states) > 0 {
				t.Fatal("仅收到请求解决通知就推定已恢复")
			}
			if scenario == "interrupted" {
				observe(strings.Replace(codexCompleted, `"status":"completed"`, `"status":"interrupted"`, 1))
			} else {
				observe(codexCompleted)
			}
			var expected []domain.NativeReplyState
			if scenario == "continued" {
				expected = []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed}
			}
			if opens != 1 || claims != 1 || closed != 1 || !slices.Equal(states, expected) {
				t.Fatalf("错误记录回执 %d %d %d %v", opens, claims, closed, states)
			}
		})
	}
}

func TestCodexQuestionKeepsReadingWhileWaiting(t *testing.T) {
	for _, end := range []string{"resolved", "cancel", "eof", "ready-and-resolved"} {
		t.Run(end, func(t *testing.T) {
			c, turn, _ := codexQuestionWire(t)
			ready := make(chan struct{})
			closed := 0
			c.w.incoming <- json.RawMessage(codexAskFrame)
			if end == "eof" {
				close(c.w.incoming)
			} else {
				if end != "cancel" {
					c.w.incoming <- json.RawMessage(codexResolved)
				}
				c.w.incoming <- json.RawMessage(strings.Replace(codexCompleted, `"status":"completed"`, `"status":"interrupted"`, 1))
			}
			open := func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
				if end == "ready-and-resolved" {
					close(ready)
				}
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
					t.Fatal("已停止或撤回的问题仍在发送")
					return domain.NativeAnswer{}, domain.Invalid
				}, Close: func() { closed++ }}, nil
			}
			err := c.observeTurn(turn, open)
			if closed != 1 || (end == "eof" && !errors.Is(err, domain.Unavailable)) || (end != "eof" && err != nil) {
				t.Fatalf("未及时撤回 %v %d", err, closed)
			}
		})
	}
}

func TestCodexQuestionPlainText(t *testing.T) {
	c, turn, replies := codexQuestionWire(t)
	var q codexQuestion
	defer q.close()
	var frame codexFrame
	if err := json.Unmarshal([]byte(`{"id":17,"method":"item/tool/requestUserInput","params":{"threadId":"session","turnId":"turn","itemId":"private-item","isBlocking":true,"questions":[{"id":"private-id","header":"限制","question":"还有什么要求？","options":null}]}}`), &frame); err != nil {
		t.Fatal(err)
	}
	var claims int
	open := func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
		if len(in.Items) != 0 || in.Text != "还有什么要求？" {
			t.Fatal("纯文本问题被改写")
		}
		return domain.NativePrompt{Ready: make(chan struct{}), Claim: func(context.Context) (domain.NativeAnswer, error) {
			claims++
			return domain.NativeAnswer{Text: "保留日期"}, nil
		}, Close: func() {}}, nil
	}
	if err := q.requestFrame(c, turn, frame, open); err != nil {
		t.Fatal(err)
	}
	if err := q.reply(c); err != nil || claims != 1 {
		t.Fatalf("答复认领次数 %d，错误 %v", claims, err)
	}
	var reply codexFrame
	if err := replies.Decode(&reply); err != nil || !reply.matchesID(17) || string(reply.Result) != `{"answers":{"private-id":{"answers":["保留日期"]}}}` {
		t.Fatal("原文或协议编号未按预期交付")
	}
}

func TestCodexDeclinedCommandReceipt(t *testing.T) {
	const resolved = `{"method":"serverRequest/resolved","params":{"threadId":"session","requestId":14}}`
	const declined = `{"method":"item/completed","params":{"threadId":"session","turnId":"turn","item":{"type":"commandExecution","id":"call","status":"declined","cwd":"/project","command":"cp source.txt result.txt"}}}`
	interrupted := strings.Replace(codexCompleted, `"status":"completed"`, `"status":"interrupted"`, 1)
	for _, tc := range []struct {
		name, confirmation, item, end string
		want                          []domain.NativeReplyState
	}{
		{"interrupted", resolved, declined, interrupted, []domain.NativeReplyState{domain.NativeReceived}},
		{"continued", resolved, declined, codexCompleted, []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed}},
		{"wrong-request", strings.Replace(resolved, "14", "15", 1), declined, interrupted, nil},
		{"wrong-item", resolved, strings.Replace(declined, `"call"`, `"other"`, 1), interrupted, nil},
		{"wrong-turn", resolved, strings.Replace(declined, `"turn"`, `"other"`, 1), interrupted, nil},
		{"wrong-command", resolved, strings.Replace(declined, "source.txt", "other.txt", 1), interrupted, nil},
		{"wrong-directory", resolved, strings.Replace(declined, "/project", "/other", 1), interrupted, nil},
		{"failed", resolved, strings.Replace(declined, "declined", "failed", 1), interrupted, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, turn, replies := codexQuestionWire(t)
			var states []domain.NativeReplyState
			ready := make(chan struct{})
			close(ready)
			done := make(chan error, 1)
			go func() {
				done <- c.observeTurn(turn, func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
					return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
						return domain.NativeAnswer{Permission: domain.DenyOnce}, nil
					}, Record: func(_ context.Context, state domain.NativeReplyState) error {
						states = append(states, state)
						return nil
					}, Close: func() {}}, nil
				})
			}()
			c.w.incoming <- json.RawMessage(permissionStart)
			c.w.incoming <- json.RawMessage(permissionRequest)
			var reply codexFrame
			if replies.Decode(&reply) != nil || string(reply.Result) != `{"decision":"cancel"}` {
				t.Fatal("未向原请求回传拒绝")
			}
			for _, frame := range []string{tc.confirmation, tc.item, tc.item, tc.end} {
				c.w.incoming <- json.RawMessage(frame)
			}
			if err := <-done; err != nil || !slices.Equal(states, tc.want) {
				t.Fatalf("拒绝命令后回执 %v，预期 %v，错误 %v", states, tc.want, err)
			}
		})
	}
}

func TestCodexMCPApprovalResult(t *testing.T) {
	const request = `{"id":41,"method":"mcpServer/elicitation/request","params":{"threadId":"session","turnId":"turn","serverName":"aw_member","mode":"form","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"list_members","tool_params":{},"persist":["session","always"]}}}`
	for _, tc := range []struct {
		name, input string
		blocked     bool
	}{
		{"tool-approval", request, true},
		{"ordinary-form", strings.Replace(request, "codex_approval_kind", "other_field", 1), false},
		{"foreign-thread", strings.Replace(request, `"session"`, `"other"`, 1), false},
		{"foreign-turn", strings.Replace(request, `"turn"`, `"other"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, replies := codexQuestionWire(t)
			c.thread = "session"
			c.w.incoming <- json.RawMessage(`{"id":1,"result":{"turn":{"id":"turn","status":"inProgress"}}}`)
			c.w.incoming <- json.RawMessage(tc.input)
			c.w.incoming <- json.RawMessage(`{"method":"turn/completed","params":{"threadId":"session","turn":{"id":"turn","status":"completed","items":[{"id":"reply","type":"agentMessage","text":"已完成"}]}}}`)
			req := domain.RunRequest{Prompt: "列出频道成员", OpenQuestion: func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
				t.Fatal("无法核对的 MCP 确认进入业务问答")
				return domain.NativePrompt{}, domain.Invalid
			}}
			var receipt domain.ExecutionReceipt
			if err := runCodex(c, req, &receipt, nil, false, true); err != nil {
				t.Fatal(err)
			}
			var start, reply codexFrame
			if replies.Decode(&start) != nil || replies.Decode(&reply) != nil || string(reply.ID) != "41" || len(reply.Error) == 0 || reply.Result != nil {
				t.Fatal("应拒绝未核实的 MCP 请求")
			}
			if tc.blocked {
				if receipt.State != domain.RunFailed || !strings.Contains(receipt.Reason, "MCP") || receipt.Text != "" {
					t.Fatalf("未说明 MCP 确认受阻，状态 %s，原因 %q，正文 %q", receipt.State, receipt.Reason, receipt.Text)
				}
			} else if receipt.State != domain.RunSucceeded || receipt.Text != "已完成" {
				t.Fatal("无关请求污染了本轮执行结果")
			}
		})
	}
}
