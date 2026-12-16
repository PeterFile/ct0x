package provider

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

const permissionStart = `{"method":"item/started","params":{"threadId":"session","turnId":"turn","item":{"type":"commandExecution","id":"call","status":"inProgress","cwd":"/project","command":"cp source.txt result.txt"}}}`
const permissionRequest = `{"id":14,"method":"item/commandExecution/requestApproval","params":{"kind":"command","threadId":"session","turnId":"turn","itemId":"call","environmentId":"local","command":"cp source.txt result.txt","cwd":"/project","availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{}},"cancel"]}}`

func TestCodexSinglePermission(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer domain.NativeAnswer
		want   string
	}{
		{"allow", domain.NativeAnswer{Permission: domain.AllowOnce}, "accept"},
		{"deny", domain.NativeAnswer{Permission: domain.DenyOnce}, "cancel"},
		{"text", domain.NativeAnswer{Text: "允许本次"}, "cancel"},
		{"mixed", domain.NativeAnswer{Permission: domain.AllowOnce, Text: "其他"}, "cancel"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, turn, replies := codexQuestionWire(t)
			var opens, claims, closed int
			ready := make(chan struct{})
			close(ready)
			var q codexQuestion
			var start, req codexFrame
			if json.Unmarshal([]byte(permissionStart), &start) != nil || json.Unmarshal([]byte(permissionRequest), &req) != nil || turn.consume(start) != nil {
				t.Fatal("事件无效")
			}
			open := func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
				opens++
				if !in.Permission || len(in.Items) > 0 || !strings.Contains(in.Text, "cp source.txt result.txt") || !strings.Contains(in.Text, "/project") {
					t.Fatal("确认信息不完整")
				}
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) { claims++; return test.answer, nil }, Close: func() { closed++ }}, nil
			}
			for range 2 {
				if err := q.requestFrame(c, turn, req, open); err != nil {
					t.Fatal(err)
				}
			}
			if opens != 1 {
				t.Fatalf("转达了 %d 次", opens)
			}
			if err := q.reply(c); err != nil {
				t.Fatal(err)
			}
			if err := q.requestFrame(c, turn, req, open); err != nil {
				t.Fatal(err)
			}
			q.close()
			var response struct {
				ID     int
				Result struct{ Decision string }
			}
			if replies.Decode(&response) != nil || response.ID != 14 || response.Result.Decision != test.want || opens != 1 || claims != 1 || closed != 1 {
				t.Fatalf("确认回传不匹配 %+v", response)
			}
		})
	}
}

func TestClaudeSinglePermission(t *testing.T) {
	const offer = `{"type":"assistant","session_id":"ask-session","parent_tool_use_id":null,"message":{"id":"msg-1","content":[{"type":"tool_use","name":"Bash","id":"tool-1","input":{"command":"cp source.txt result.txt","description":"copy"}}]}}`
	const request = `{"type":"control_request","request_id":"request-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tool-1","permission_suggestions":[],"input":{"command":"cp source.txt result.txt","description":"copy"}}}`
	for _, tc := range []struct {
		name       string
		permission domain.NativePermission
		behavior   string
	}{
		{"allow", domain.AllowOnce, "allow"}, {"deny", domain.DenyOnce, "deny"}, {"empty", "", "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, read := claudeQuestionPipe(t)
			c.w.incoming <- json.RawMessage(offer)
			c.w.incoming <- json.RawMessage(request)
			c.w.incoming <- json.RawMessage(request)
			ready := make(chan struct{})
			close(ready)
			opens := 0
			var states []domain.NativeReplyState
			req := domain.RunRequest{Prompt: "test", CWD: "/project/" + strings.Repeat("a", 32), OpenQuestion: func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
				opens++
				if !in.Permission || !strings.Contains(in.Text, "cp source.txt result.txt") {
					t.Error("确认正文不完整")
				}
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
					return domain.NativeAnswer{Permission: tc.permission}, nil
				}, Record: func(_ context.Context, state domain.NativeReplyState) error {
					states = append(states, state)
					return nil
				}, Close: func() {}}, nil
			}}
			done := make(chan error)
			go func() { _, err := c.runTurn(req); done <- err }()
			var user, reply json.RawMessage
			if read.Decode(&user) != nil || read.Decode(&reply) != nil {
				t.Fatal("未收到原生确认结果")
			}
			if tc.permission == domain.DenyOnce {
				c.w.incoming <- json.RawMessage(`{"type":"user","session_id":"ask-session","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","is_error":true,"content":"请求未获允许。请勿以业务问答替代原生操作确认。"}]}}`)
			} else if tc.permission == "" {
				c.w.incoming <- json.RawMessage(`{"type":"user","session_id":"ask-session","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","is_error":true,"content":"未核实的错误"}]}}`)
			}
			c.w.incoming <- json.RawMessage(claudeAskEnd)
			if err := <-done; err != nil || opens != 1 || !strings.Contains(string(reply), `"behavior":"`+tc.behavior+`"`) || strings.Contains(string(reply), "updatedPermissions") || (tc.behavior == "allow") != strings.Contains(string(reply), "cp source.txt result.txt") {
				t.Fatalf("转达 %d 次，回传 %s，错误 %v", opens, reply, err)
			}
			if tc.permission == domain.DenyOnce && !slices.Equal(states, []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed}) || tc.permission != domain.DenyOnce && len(states) > 0 {
				t.Fatalf("原生拒绝回执与事实不符 %v", states)
			}
		})
	}
}

const acpCommandStart = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-acp","update":{"sessionUpdate":"tool_call","name":"shell","toolCallId":"call","kind":"execute","status":"pending","rawInput":{"cwd":"/project"}}}}`
const acpCommandInput = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-acp","update":{"sessionUpdate":"tool_call_update","toolCallId":"call","status":"in_progress","rawInput":{"cwd":"/project","command":"cp source.txt result.txt"}}}}`
const acpPermissionRequest = `{"jsonrpc":"2.0","method":"session/request_permission","id":102,"params":{"sessionId":"session-acp","toolCall":{"toolCallId":"call","name":"shell","kind":"execute","status":"pending","rawInput":{"cwd":"/project","command":"cp source.txt result.txt"}},"options":[{"kind":"allow_always","optionId":"always"},{"kind":"allow_once","optionId":"once"},{"kind":"reject_once","optionId":"reject"}]}}`

func TestACPSinglePermission(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answer   domain.NativeAnswer
		decision string
	}{
		{"allow", domain.NativeAnswer{Permission: domain.AllowOnce}, "once"}, {"deny", domain.NativeAnswer{Text: "同意"}, "reject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, tc.answer, nil)
			for _, frame := range []string{acpCommandStart, acpCommandInput, acpPermissionRequest, acpPermissionRequest} {
				run.send(frame)
			}
			q := run.question(t)
			if !q.Permission || !strings.Contains(q.Text, "cp source.txt result.txt") {
				t.Fatal("确认内容不符")
			}
			close(run.ready)
			run.expect(t, `"optionId":"`+tc.decision+`"`)
			run.send(strings.Replace(acpCompleteQuestion, "question-1", "call", 1))
			run.send(acpEndPrompt)
			run.verify(t, 1, 1, domain.NativeReceived, domain.NativeResumed)
		})
	}
}

func TestACPRejectedCommandEndsTurn(t *testing.T) {
	const failed = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-acp","update":{"sessionUpdate":"tool_call_update","toolCallId":"call","status":"failed"}}}`
	const cancelled = `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled"}}`
	for _, tc := range []struct {
		name   string
		answer domain.NativeAnswer
		want   string
	}{
		{"deny", domain.NativeAnswer{Permission: domain.DenyOnce}, "拒绝"},
		{"text", domain.NativeAnswer{Text: "允许本次"}, approvalBlocked},
		{"unavailable", domain.NativeAnswer{}, approvalBlocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled := tc.name != "unavailable"
			run := runACPQuestion(t, enabled, tc.answer, nil)
			run.send(acpCommandStart)
			run.send(acpCommandInput)
			run.send(acpPermissionRequest)
			if enabled {
				run.question(t)
				close(run.ready)
			}
			run.expect(t, `"optionId":"reject"`)
			run.send(failed)
			run.send(cancelled)
			if enabled {
				run.verify(t, 1, 1, domain.NativeReceived)
			} else {
				run.verify(t, 0, 0)
			}
			if run.err != nil || run.result.state != domain.RunFailed || !strings.Contains(run.result.reason, tc.want) {
				t.Fatalf("拒绝后终态不符，状态 %q，原因 %q，错误 %v", run.result.state, run.result.reason, run.err)
			}
		})
	}
	t.Run("unrelated-receipt", func(t *testing.T) {
		run := runACPQuestion(t, true, domain.NativeAnswer{Permission: domain.DenyOnce}, nil)
		run.send(acpCommandStart)
		run.send(acpCommandInput)
		run.send(acpPermissionRequest)
		run.question(t)
		close(run.ready)
		run.expect(t, `"optionId":"reject"`)
		run.send(strings.Replace(failed, `"call"`, `"other"`, 1))
		run.send(cancelled)
		run.verify(t, 1, 1)
		if run.err == nil || run.result.state != "" {
			t.Fatal("其他工具的回执不能证明原命令被拒绝")
		}
	})
}

func TestPermissionRejectsAmbiguousRequests(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		both           bool
	}{
		{"foreign-turn", `"turn"`, `"foreign"`, false},
		{"foreign-folder", "/project", "/other", false},
		{"different", "cp source.txt result.txt", "cp another result.txt", false},
		{"credential", "cp source.txt result.txt", "curl -H 'Authorization: Bearer fixture'", true},
		{"hidden-line", "cp source.txt result.txt", `echo safe\necho other`, true},
		{"only-session", `"accept"`, `"acceptForSession"`, false},
		{"network-request", `"kind":"command"`, `"kind":"command","networkApprovalContext":{}`, false},
		{"duplicate", `"cwd":`, `"cwd":"/hidden","cwd":`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, turn, replies := codexQuestionWire(t)
			var start, request codexFrame
			raw := permissionStart
			if tc.both {
				raw = strings.Replace(raw, tc.from, tc.to, 1)
			}
			if json.Unmarshal([]byte(raw), &start) != nil || json.Unmarshal([]byte(strings.Replace(permissionRequest, tc.from, tc.to, 1)), &request) != nil || turn.consume(start) != nil {
				t.Fatal("测试帧无效")
			}
			var q codexQuestion
			err := q.requestFrame(c, turn, request, func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
				t.Fatal("不可靠的请求不应显示")
				return domain.NativePrompt{}, nil
			})
			var rejected codexFrame
			if err != nil || replies.Decode(&rejected) != nil || len(rejected.Error) == 0 || turn.permissionFailure != approvalBlocked {
				t.Fatal("未说明原生确认受阻")
			}
		})
	}
}

func TestPermissionCancellation(t *testing.T) {
	t.Run("codex-resolved-during-claim", func(t *testing.T) {
		c, turn, replies := codexQuestionWire(t)
		ready := make(chan struct{})
		close(ready)
		c.w.incoming <- json.RawMessage(permissionStart)
		c.w.incoming <- json.RawMessage(permissionRequest)
		closed := false
		err := c.observeTurn(turn, func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
			return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
				c.w.incoming <- json.RawMessage(`{"method":"serverRequest/resolved","params":{"threadId":"session","requestId":14}}`)
				c.w.incoming <- json.RawMessage(codexCompleted)
				return domain.NativeAnswer{Permission: domain.AllowOnce}, nil
			}, Close: func() { closed = true }}, nil
		})
		c.w.input.Close()
		var response codexFrame
		if err != nil || !closed || replies.Decode(&response) == nil {
			t.Fatal("已失效的命令不应收到批准", err)
		}
	})
	t.Run("acp", func(t *testing.T) {
		run := runACPQuestion(t, true, domain.NativeAnswer{Permission: domain.AllowOnce}, nil)
		run.send(acpCommandStart)
		run.send(acpCommandInput)
		run.send(acpPermissionRequest)
		run.question(t)
		run.send(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":102}}`)
		close(run.ready)
		run.expect(t, `"outcome":"cancelled"`)
		run.send(acpEndPrompt)
		run.verify(t, 0, 1)
	})
}

func TestPermissionRejectsReboundTool(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"wrong-command", "cp source.txt result.txt", "cp another result.txt", `"optionId":"reject"`},
		{"wrong-session", "session-acp", "foreign", `"outcome":"cancelled"`},
		{"shared-option", `"optionId":"once"`, `"optionId":"always"`, `"outcome":"cancelled"`},
		{"only-permanent", `"kind":"allow_once"`, `"kind":"allow_always"`, `"outcome":"cancelled"`},
		{"child", `"sessionId":`, `"_meta":{"opencode/child-session":"child"},"sessionId":`, `"outcome":"cancelled"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, domain.NativeAnswer{Permission: domain.AllowOnce}, nil)
			run.send(acpCommandStart)
			run.send(acpCommandInput)
			run.send(strings.Replace(acpPermissionRequest, tc.from, tc.to, 1))
			run.expect(t, tc.want)
			run.send(acpEndPrompt)
			run.verify(t, 0, 0)
			if run.result.state != domain.RunFailed || run.result.reason != approvalBlocked {
				t.Fatal("未向用户说明原生操作受阻")
			}
		})
	}
}

func TestACPPendingCommandChange(t *testing.T) {
	for _, tc := range []struct {
		name, update string
		reject       bool
	}{
		{"command", strings.Replace(acpCommandInput, "cp source.txt result.txt", "cp source.txt other.txt", 1), true},
		{"directory", strings.Replace(acpCommandInput, "/project", "/other", 1), true},
		{"different-tool", strings.Replace(acpCommandInput, `"rawInput":`, `"name":"write","rawInput":`, 1), true},
		{"reused-id", acpCommandStart, true},
		{"unchanged", acpCommandInput, false},
		{"other-id", strings.Replace(acpCommandStart, `"call"`, `"other"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, domain.NativeAnswer{Permission: domain.AllowOnce}, nil)
			run.send(acpCommandStart)
			run.send(acpCommandInput)
			run.send(acpPermissionRequest)
			run.question(t)
			run.send(tc.update)
			close(run.ready)
			if tc.reject {
				run.expect(t, `"id":102`, `"optionId":"reject"`)
				run.send(acpEndPrompt)
				run.verify(t, 0, 1)
				if run.err != nil || run.result.state != domain.RunFailed || run.result.reason != approvalBlocked {
					t.Fatal("未说明操作内容发生变化后确认受阻")
				}
				return
			}
			run.expect(t, `"id":102`, `"optionId":"once"`)
			run.send(strings.Replace(acpCompleteQuestion, "question-1", "call", 1))
			run.send(acpEndPrompt)
			run.verify(t, 1, 1, domain.NativeReceived, domain.NativeResumed)
		})
	}
}
