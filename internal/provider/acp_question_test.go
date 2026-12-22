package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const acpMultiForm = `{"mode":"form","sessionId":"session-acp","toolCallId":"question-1","message":"选择导出方式","requestedSchema":{"type":"object","properties":{"format":{"type":"string","title":"格式","oneOf":[{"const":"csv","title":"表格","description":"便于查看"},{"const":"zip","title":"压缩包"}]},"format_custom":{"type":"string","title":"其他"},"region":{"type":"array","title":"地区","items":{"anyOf":[{"const":"north","title":"华北"},{"const":"south","title":"华南"}]}},"region_custom":{"type":"string","title":"补充"}},"required":[]}}`
const acpTextForm = `{"mode":"form","sessionId":"session-acp","message":"请补充","requestedSchema":{"type":"object","properties":{"message":{"type":"string","title":"格式"}}}}`
const acpBeginQuestion = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-acp","update":{"sessionUpdate":"tool_call","name":"question","toolCallId":"question-1","status":"pending","kind":"other"}}}`
const acpCompleteQuestion = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session-acp","update":{"sessionUpdate":"tool_call_update","toolCallId":"question-1","status":"completed"}}}`
const acpEndPrompt = `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`

type acpQuestionRun struct {
	input                    chan json.RawMessage
	cancel                   chan struct{}
	ready                    chan struct{}
	finish                   chan struct{}
	opened                   chan domain.NativeQuestion
	read                     *json.Decoder
	result                   adapterResult
	err                      error
	accepted, closed, claims int
	states                   []domain.NativeReplyState
	stop                     context.CancelFunc
}

func runACPQuestion(t *testing.T, enabled bool, answer domain.NativeAnswer, claimErr error) *acpQuestionRun {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	run := &acpQuestionRun{input: make(chan json.RawMessage, 16), cancel: make(chan struct{}), ready: make(chan struct{}), opened: make(chan domain.NativeQuestion, 2), read: json.NewDecoder(r), finish: make(chan struct{}), stop: cancel}
	t.Cleanup(func() { cancel(); r.Close(); w.Close() })
	req := domain.RunRequest{CWD: t.TempDir(), Prompt: "请求导出", ClaimToken: fixtureClaim}
	if enabled {
		req.OpenQuestion = func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
			if run.accepted != 1 || q.NativeSessionID != "session-acp" || q.ExpiresAt == nil {
				return domain.NativePrompt{}, domain.Invalid
			}
			run.opened <- q
			return domain.NativePrompt{Ready: run.ready, Claim: func(context.Context) (domain.NativeAnswer, error) { run.claims++; return answer, claimErr },
				Record: func(_ context.Context, state domain.NativeReplyState) error {
					run.states = append(run.states, state)
					return nil
				}, Close: func() { run.closed++ }}, nil
		}
	}
	event := func(e domain.ProviderEvent) error {
		if e.AcceptedAt != nil {
			run.accepted++
		}
		return nil
	}
	conn := &wire{ctx: ctx, input: w, incoming: run.input}
	connection := newACPDriver(ACPSpec{}, conn, run.cancel, req, &activitySink{event: event}, &domain.ExecutionReceipt{}, event)
	go func() {
		defer close(run.finish)
		defer w.Close()
		run.result, run.err = connection.run(req, nil)
	}()
	var init struct {
		Params struct{ ClientCapabilities map[string]json.RawMessage }
	}
	if run.read.Decode(&init) != nil || init.Params.ClientCapabilities == nil {
		t.Fatal("缺少初始化声明")
	}
	caps := init.Params.ClientCapabilities
	if enabled && (string(caps["elicitation"]) != `{"form":{}}` || len(caps) != 1) || !enabled && len(caps) != 0 {
		t.Fatalf("提问能力声明错误 %s", caps)
	}
	run.send(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`)
	run.expect(t, "session/new")
	run.send(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"session-acp"}}`)
	run.expect(t, "session/prompt")
	return run
}

func (run *acpQuestionRun) send(raw string) { run.input <- json.RawMessage(raw) }

func (run *acpQuestionRun) ask(id, params string) {
	run.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"elicitation/create","params":%s}`, id, params))
}

func (run *acpQuestionRun) expect(t *testing.T, parts ...string) {
	t.Helper()
	var raw json.RawMessage
	if err := run.read.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		if !strings.Contains(string(raw), part) {
			t.Fatalf("回传 %s 缺少 %s", raw, part)
		}
	}
}

func (run *acpQuestionRun) question(t *testing.T) domain.NativeQuestion {
	t.Helper()
	select {
	case q := <-run.opened:
		return q
	case <-time.After(time.Second):
		t.Fatal("原轮未向用户提问")
	}
	return domain.NativeQuestion{}
}

func (run *acpQuestionRun) verify(t *testing.T, claims, closed int, states ...domain.NativeReplyState) {
	t.Helper()
	select {
	case <-run.finish:
	case <-time.After(2 * time.Second):
		t.Fatal("退出未关闭原生问题")
	}
	if run.claims != claims || run.closed != closed || !slices.Equal(run.states, states) {
		t.Fatalf("认领 %d 关闭 %d 回执 %v", run.claims, run.closed, run.states)
	}
}

func TestACPFormQuestionRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer domain.NativeAnswer
		want   string
	}{
		{"custom", domain.NativeAnswer{Answers: []domain.QuestionAnswer{
			{QuestionID: "q1", OptionIDs: []domain.ID{"o1"}, Text: "写入表头"},
			{QuestionID: "q2", OptionIDs: []domain.ID{"o2", "o1"}, Text: "排除北京"},
		}}, `"content":{"format_custom":"表格，写入表头","region":["north","south"],"region_custom":"排除北京"}`},
		{"choices", domain.NativeAnswer{Answers: []domain.QuestionAnswer{
			{QuestionID: "q1", OptionIDs: []domain.ID{"o2"}},
			{QuestionID: "q2", OptionIDs: []domain.ID{"o1"}},
		}}, `"content":{"format":"zip","region":["north"]}`},
		{"natural", domain.NativeAnswer{Text: "第一项即可，地区不限"}, `"content":{"format_custom":"第一项即可，地区不限"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, tc.answer, nil)
			run.send(acpBeginQuestion)
			run.ask(`"selection"`, acpMultiForm)
			q := run.question(t)
			if q.Text != "选择导出方式" || len(q.Items) != 2 || q.Items[0].ID != "q1" || q.Items[0].Options[0].Impact != "便于查看" || q.Items[1].Kind != domain.QuestionMultiple {
				t.Fatalf("题目 %v", q)
			}
			run.ask(`"selection"`, acpMultiForm)
			run.send(`{"jsonrpc":"2.0","method":"session/request_permission","id":102,"params":{"sessionId":"session-acp","options":[{"kind":"allow_once","optionId":"allow"},{"kind":"reject_once","optionId":"deny"}]}}`)
			run.expect(t, `"id":102`, `"optionId":"deny"`)
			close(run.ready)
			run.expect(t, `"id":"selection"`, `"action":"accept"`, tc.want)
			run.send(acpCompleteQuestion)
			run.send(acpCompleteQuestion)
			run.ask(`"selection"`, acpMultiForm)
			run.send(acpEndPrompt)
			run.verify(t, 1, 1, domain.NativeReceived, domain.NativeResumed)
			if run.err != nil || run.result.state != domain.RunFailed || run.result.reason != approvalBlocked {
				t.Fatalf("原轮未继续 %v", run.err)
			}
		})
	}
}

func TestACPFormGenericAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, params string
		answer       domain.NativeAnswer
		want         string
	}{
		{"direct-option", strings.Replace(acpTextForm, `"type":"string"`, `"type":"string","enum":["CSV","ZIP"]`, 1), domain.NativeAnswer{Text: "CSV"}, `"content":{"message":"CSV"}`},
		{"text", acpTextForm, domain.NativeAnswer{Text: "自定义正文"}, `"content":{"message":"自定义正文"}`},
		{"boolean", strings.Replace(acpTextForm, `"type":"string"`, `"type":"boolean"`, 1), domain.NativeAnswer{Answers: []domain.QuestionAnswer{{QuestionID: "q1", OptionIDs: []domain.ID{"o2"}}}}, `"content":{"message":false}`},
		{"enum", strings.Replace(acpTextForm, `"type":"string"`, `"type":"string","enum":["CSV","ZIP"]`, 1), domain.NativeAnswer{Answers: []domain.QuestionAnswer{{QuestionID: "q1", OptionIDs: []domain.ID{"o1"}}}}, `"content":{"message":"CSV"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, tc.answer, nil)
			run.ask("13", tc.params)
			run.question(t)
			close(run.ready)
			run.expect(t, `"id":13`, `"action":"accept"`, tc.want)
			run.send(acpCompleteQuestion)
			run.send(acpEndPrompt)
			run.verify(t, 1, 1)
			if run.err != nil || run.result.state != domain.RunSucceeded {
				t.Fatalf("扩展运行器未正常结束 %v", run.err)
			}
		})
	}
}

func TestACPFormInvalidRequest(t *testing.T) {
	replace := func(from, to string) string { return strings.Replace(acpTextForm, from, to, 1) }
	for _, tc := range []struct{ name, params string }{
		{"disabled", acpTextForm},
		{"foreign", replace("session-acp", "another")},
		{"explicit-url", replace(`"mode":"form"`, `"mode":"url"`)},
		{"url-field", replace(`"title":"格式"`, `"title":"格式","format":"uri"`)},
		{"credential", replace("格式", "请输入密码")},
		{"hidden", replace(`"title":"格式"`, `"title":"格式","hidden":true`)},
		{"token", replace("格式", "GitHub token")},
		{"claim", replace("格式", fixtureClaim)},
		{"unknown-tool", acpMultiForm},
		{"empty-tool", replace(`"mode":"form"`, `"mode":"form","toolCallId":null`)},
		{"unknown-field", replace(`"type":"string"`, `"type":"integer"`)},
		{"duplicate", replace(`"title":"格式"`, `"title":"字段","title":"格式"`)},
		{"bad-required", replace(`"type":"object"`, `"type":"object","required":["unknown"]`)},
		{"wrong-case", replace("sessionId", "SESSIONID")},
		{"child", replace(`"mode":"form"`, `"mode":"form","_meta":{"opencode/child-session":"sub"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, tc.name != "disabled", domain.NativeAnswer{Text: "不能发送"}, nil)
			close(run.ready)
			run.ask("99", tc.params)
			run.expect(t, `"id":99`, `"code":-32602`)
			run.send(acpEndPrompt)
			run.verify(t, 0, 0)
			if len(run.opened) != 0 || run.err != nil {
				t.Fatal("不安全的表单进入了工作区")
			}
		})
	}
}

func TestACPFormStopAndReceipt(t *testing.T) {
	for _, mode := range []string{"abort", "deadline", "disconnected", "withdrawn", "expired", "uncertain", "failed", "foreign", "cancelled", "stale-option", "receipt-only"} {
		t.Run(mode, func(t *testing.T) {
			var claimErr error
			if mode == "expired" {
				claimErr = domain.PreconditionFailed
			}
			answer := domain.NativeAnswer{Text: "直接答复"}
			if mode == "stale-option" {
				answer = domain.NativeAnswer{Answers: []domain.QuestionAnswer{{QuestionID: "q1", OptionIDs: []domain.ID{"invalid"}}, {QuestionID: "q2", Text: "答复"}}}
			}
			run := runACPQuestion(t, true, answer, claimErr)
			run.send(acpBeginQuestion)
			run.ask("5", acpMultiForm)
			run.question(t)
			switch mode {
			case "abort":
				close(run.cancel)
				run.expect(t, "session/cancel")
				run.send(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled"}}`)
				run.verify(t, 0, 1)
				if run.err != nil || run.result.state != domain.RunAborted {
					t.Fatal("取消未生效")
				}
				return
			case "deadline":
				run.stop()
				run.verify(t, 0, 1)
				if !errors.Is(run.err, context.Canceled) {
					t.Fatal("未结束失效上下文")
				}
				return
			case "disconnected":
				close(run.input)
				run.verify(t, 0, 1)
				if run.err == nil {
					t.Fatal("丢失回执未标记")
				}
				return
			case "withdrawn":
				run.send(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":5}}`)
				close(run.ready)
				run.expect(t, `"action":"cancel"`)
				run.send(acpEndPrompt)
				run.verify(t, 0, 1)
				return
			}
			close(run.ready)
			switch mode {
			case "expired", "stale-option":
				run.expect(t, `"action":"cancel"`)
			default:
				run.expect(t, `"action":"accept"`)
			}
			switch mode {
			case "failed":
				run.send(strings.Replace(acpCompleteQuestion, "completed", "failed", 1))
			case "foreign":
				run.send(strings.Replace(acpCompleteQuestion, "session-acp", "foreign", 1))
			case "uncertain":
				close(run.input)
				run.verify(t, 1, 1)
				return
			case "cancelled":
				run.send(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":5}}`)
			case "receipt-only":
				run.send(acpCompleteQuestion)
				run.send(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"refusal"}}`)
				run.verify(t, 1, 1, domain.NativeReceived)
				return
			}
			run.send(acpEndPrompt)
			run.verify(t, 1, 1)
		})
	}
}

func TestACPFormRequestIdentity(t *testing.T) {
	for _, tc := range []struct{ name, other string }{
		{"changed-form", `{"jsonrpc":"2.0","method":"elicitation/create","id":"selection","params":` + acpTextForm + `}`},
		{"permission", `{"jsonrpc":"2.0","method":"session/request_permission","id":"selection","params":{"sessionId":"session-acp","options":[]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runACPQuestion(t, true, domain.NativeAnswer{Text: "原答复"}, nil)
			run.send(acpBeginQuestion)
			run.ask(`"selection"`, acpMultiForm)
			run.question(t)
			run.send(tc.other)
			close(run.ready)
			run.verify(t, 0, 1)
			if !errors.Is(run.err, domain.Unavailable) {
				t.Fatal("协议编号被替换")
			}
		})
	}
}

func TestACPFormConsecutive(t *testing.T) {
	run := runACPQuestion(t, true, domain.NativeAnswer{Text: "一次原话"}, nil)
	close(run.ready)
	var keys []string
	for _, id := range []string{`"1"`, "1"} {
		run.send(acpBeginQuestion)
		run.ask(id, acpMultiForm)
		keys = append(keys, run.question(t).Key)
		run.expect(t, `"id":`+id, `"content":{"format_custom":"一次原话"}`)
		run.send(acpCompleteQuestion)
	}
	run.send(acpEndPrompt)
	run.verify(t, 2, 2, domain.NativeReceived, domain.NativeResumed, domain.NativeReceived, domain.NativeResumed)
	if keys[0] == keys[1] || run.err != nil {
		t.Fatal("不同请求合并")
	}
}

func TestACPQuestionPermissionConfig(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var config struct{ Permission map[string]string }
		if json.Unmarshal(openCodeModelConfig("test", 1234, openCodeTools{questions: enabled}), &config) != nil {
			t.Fatal("无法读取隔离策略")
		}
		count := 2
		if enabled {
			count++
		}
		if config.Permission["*"] != "deny" || config.Permission["read"] != "allow" || (config.Permission["question"] == "allow") != enabled || len(config.Permission) != count {
			t.Fatal("意外改变隔离权限")
		}
	}
}

func TestACPFormStandaloneQuestions(t *testing.T) {
	run := runACPQuestion(t, true, domain.NativeAnswer{Text: "两份"}, nil)
	close(run.ready)
	for _, id := range []string{"101", "102"} {
		run.ask(id, acpTextForm)
		run.question(t)
		run.expect(t, `"id":`+id, `"content":{"message":"两份"}`)
	}
	run.send(acpEndPrompt)
	run.verify(t, 2, 2)
	if run.err != nil || run.result.state != domain.RunSucceeded {
		t.Fatal("独立提问未完成")
	}
}
