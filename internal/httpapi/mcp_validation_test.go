package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode"

	"agentworkspace/internal/domain"
)

func TestMCPDecodeFieldLevelChineseErrors(t *testing.T) {
	calls := 0
	s := serverFor(t, apiStub{
		auth: func(string) (domain.ExecutionIdentity, error) {
			return domain.ExecutionIdentity{MemberID: "member"}, nil
		},
		tool: func(domain.ExecutionIdentity, domain.MemberCall) (any, error) {
			calls++
			return map[string]any{"ok": true}, nil
		},
	}, DefaultAddress)
	headers := http.Header{
		"Accept":               {"application/json, text/event-stream"},
		"Authorization":        {"Bearer private"},
		"Mcp-Protocol-Version": {domain.MemberMCPVersion},
	}
	call := func(t *testing.T, tool, args string) (int, string) {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, args)
		w := callHTTP(t, s, http.MethodPost, domain.MemberMCPPath, body, headers)
		var reply struct {
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Error == nil {
			t.Fatalf("%s(%s) expected JSON-RPC error, got HTTP %d %s", tool, args, w.Code, w.Body.String())
		}
		return reply.Error.Code, reply.Error.Message
	}

	cases := []struct {
		name  string
		tool  string
		args  string
		wants []string
	}{
		{
			name:  "proposal cannot supply an identity",
			tool:  "propose_memory",
			args:  `{"idempotency_key":"k1","content":"候选","source":"第 8 页","bot_id":"other"}`,
			wants: []string{"bot_id", "未知"},
		},
		{
			name:  "proposal needs a source",
			tool:  "propose_memory",
			args:  `{"idempotency_key":"k1","content":"候选"}`,
			wants: []string{"source", "必填"},
		},
		{
			name:  "proposal cannot replace a source",
			tool:  "propose_memory",
			args:  `{"idempotency_key":"k1","content":"候选","source":"第 8 页","source":"第 9 页"}`,
			wants: []string{"source", "重复"},
		},
		{
			name:  "unknown field artifacts on handback_work",
			tool:  "handback_work",
			args:  `{"idempotency_key":"k1","task_id":"t1","report":"结论","artifacts":[]}`,
			wants: []string{"artifacts", "未知"},
		},
		{
			name:  "unknown field on create_task",
			tool:  "create_task",
			args:  `{"idempotency_key":"k1","title":"标题","extra_field":"bad"}`,
			wants: []string{"extra_field", "未知"},
		},
		{
			name:  "missing required fields on handback_work",
			tool:  "handback_work",
			args:  `{"idempotency_key":"k1"}`,
			wants: []string{"task_id", "report", "必填"},
		},
		{
			name:  "duplicate key",
			tool:  "list_members",
			args:  `{"limit":1,"limit":2}`,
			wants: []string{"limit", "重复"},
		},
		{
			name:  "wrong type for limit",
			tool:  "read_history",
			args:  `{"limit":"10"}`,
			wants: []string{"limit", "整数"},
		},
		{
			name:  "enum mismatch read_history kind",
			tool:  "read_history",
			args:  `{"kind":"bogus"}`,
			wants: []string{"kind", "bogus", "message", "report", "execution"},
		},
		{
			name:  "enum mismatch coordinate_task action",
			tool:  "coordinate_task",
			args:  `{"idempotency_key":"k1","task_id":"t1","action":"delete"}`,
			wants: []string{"action", "delete", "append", "pause", "resume"},
		},
		{
			name:  "enum mismatch channel_todos action",
			tool:  "channel_todos",
			args:  `{"action":"remove"}`,
			wants: []string{"action", "remove", "list", "add", "update"},
		},
		{
			name:  "enum mismatch handback_work outcome",
			tool:  "handback_work",
			args:  `{"idempotency_key":"k1","task_id":"t1","report":"ok","outcome":"done"}`,
			wants: []string{"outcome", "done", "partial", "blocked", "completed"},
		},
		{
			name:  "enum mismatch nested question item kind",
			tool:  "propose_task_decision",
			args:  `{"idempotency_key":"k1","question":"请选择","items":[{"id":"q1","kind":"freeform","text":"问题","options":[{"id":"a","label":"是"},{"id":"b","label":"否"}]}]}`,
			wants: []string{"items[0].kind", "freeform", "yes_no", "single", "multiple"},
		},
		{
			name:  "read_history limit above aligned cap 50",
			tool:  "read_history",
			args:  `{"limit":51}`,
			wants: []string{"limit", "51", "50"},
		},
		{
			name:  "read_history around above 10",
			tool:  "read_history",
			args:  `{"message_id":"m1","around":11}`,
			wants: []string{"around", "11", "10"},
		},
		{
			name:  "empty idempotency_key",
			tool:  "handback_work",
			args:  `{"idempotency_key":"","task_id":"t1","report":"结论"}`,
			wants: []string{"idempotency_key"},
		},
		{
			name:  "idempotency_key with space",
			tool:  "handback_work",
			args:  `{"idempotency_key":"bad key","task_id":"t1","report":"结论"}`,
			wants: []string{"idempotency_key", "空格"},
		},
		{
			name:  "idempotency_key exceeding 128 utf8 bytes",
			tool:  "handback_work",
			args:  fmt.Sprintf(`{"idempotency_key":%q,"task_id":"t1","report":"结论"}`, strings.Repeat("键", 43)),
			wants: []string{"idempotency_key", "128", "129"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := call(t, tc.tool, tc.args)
			if code != -32602 {
				t.Fatalf("code = %d, want -32602 (msg=%q)", code, msg)
			}
			if msg == "工具参数无效" || msg == "请求参数有误" {
				t.Fatalf("got generic error %q, want field-level Chinese guidance", msg)
			}
			for _, want := range tc.wants {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q missing %q", msg, want)
				}
			}
		})
	}
	if calls != 0 {
		t.Fatalf("invalid tool calls reached service %d times", calls)
	}
}

func TestMCPWriteToolResultPreservesProblemMessages(t *testing.T) {
	t.Run("domain invalid preserves detailed message in JSON-RPC error", func(t *testing.T) {
		w := httptest.NewRecorder()
		err := fmt.Errorf("validate: %w", domain.Problem{Code: domain.Invalid, Message: "参数 report 超过 8192 UTF-8 字节上限"})
		writeToolResult(w, json.RawMessage("1"), nil, err, nil)
		var reply struct {
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Error == nil {
			t.Fatalf("unexpected response: %s", w.Body.String())
		}
		if reply.Error.Code != -32602 || reply.Error.Message != "参数 report 超过 8192 UTF-8 字节上限" {
			t.Fatalf("got code=%d message=%q", reply.Error.Code, reply.Error.Message)
		}
	})

	for _, tc := range []struct {
		name        string
		err         error
		wantCode    domain.Code
		wantMessage string
		forbid      string
	}{
		{
			name:        "wrapped forbidden problem",
			err:         fmt.Errorf("gate: %w", domain.Problem{Code: domain.Forbidden, Message: "该成员的 Agent 没有可用的报告回交工具通道"}),
			wantCode:    domain.Forbidden,
			wantMessage: "该成员的 Agent 没有可用的报告回交工具通道",
		},
		{
			name:        "conflict problem",
			err:         domain.Problem{Code: domain.Conflict, Message: "当前任务的委派预算已用尽"},
			wantCode:    domain.Conflict,
			wantMessage: "当前任务的委派预算已用尽",
		},
		{
			name:        "precondition failed problem",
			err:         domain.Problem{Code: domain.PreconditionFailed, Message: "负责人当前执行已结束，需开始新的执行才能发起委派。"},
			wantCode:    domain.PreconditionFailed,
			wantMessage: "负责人当前执行已结束，需开始新的执行才能发起委派。",
		},
		{
			name:        "not found problem",
			err:         domain.Problem{Code: domain.NotFound, Message: "找不到指定报告"},
			wantCode:    domain.NotFound,
			wantMessage: "找不到指定报告",
		},
		{
			name:        "internal problem sanitized",
			err:         fmt.Errorf("db: %w", domain.Problem{Code: domain.Internal, Message: "sqlite secret token leak"}),
			wantCode:    domain.Internal,
			wantMessage: "内部错误",
			forbid:      "secret",
		},
		{
			name:        "unexpected error sanitized",
			err:         fmt.Errorf("raw secret credential"),
			wantCode:    domain.Internal,
			wantMessage: "内部错误",
			forbid:      "secret",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			observed := 0
			writeToolResult(w, json.RawMessage("1"), nil, tc.err, func() { observed++ })
			if observed != 0 {
				t.Fatal("error result should not call observe")
			}
			var reply struct {
				Result struct {
					Content []struct{ Text string } `json:"content"`
					IsError bool                    `json:"isError"`
				} `json:"result"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || !reply.Result.IsError || len(reply.Result.Content) != 1 {
				t.Fatalf("unexpected tool result: %s", w.Body.String())
			}
			var problem domain.Problem
			if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), &problem); err != nil {
				t.Fatalf("unmarshal problem: %v", err)
			}
			if problem.Code != tc.wantCode || problem.Message != tc.wantMessage {
				t.Fatalf("got problem %+v, want code=%s message=%q", problem, tc.wantCode, tc.wantMessage)
			}
			if tc.forbid != "" && strings.Contains(w.Body.String(), tc.forbid) {
				t.Fatalf("response leaked internal detail %q: %s", tc.forbid, w.Body.String())
			}
		})
	}
}

func TestMCPHandbackAndReadHistoryGuidesAndSchema(t *testing.T) {
	handbackDesc, handbackRaw := fetchToolGuide(t, domain.ToolHandbackWork)
	if strings.IndexFunc(handbackDesc, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		t.Fatalf("handback_work guide contains Han runes: %q", handbackDesc)
	}
	for _, want := range []string{"8192", "UTF-8", "write_dir", "outcome"} {
		if !strings.Contains(handbackDesc, want) {
			t.Errorf("handback_work guide missing %q: %q", want, handbackDesc)
		}
	}
	if strings.Contains(string(handbackRaw), `"maxLength"`) {
		t.Fatalf("handback_work schema must not advertise char-based maxLength: %s", handbackRaw)
	}
	var hbSchema toolSchema
	if err := json.Unmarshal(handbackRaw, &hbSchema); err != nil || hbSchema.Properties == nil {
		t.Fatalf("parse handback_work schema: %v", err)
	}
	outcome := (*hbSchema.Properties)["outcome"]
	wantOutcomes := []string{"partial", "blocked", "completed"}
	if !slices.Equal(outcome.Enum, wantOutcomes) || outcome.Description == "" {
		t.Fatalf("handback_work.outcome enum=%v desc=%q, want %v", outcome.Enum, outcome.Description, wantOutcomes)
	}

	historyDesc, historyRaw := fetchToolGuide(t, domain.ToolReadHistory)
	if strings.IndexFunc(historyDesc, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		t.Fatalf("read_history guide contains Han runes: %q", historyDesc)
	}
	for _, want := range []string{"<kind>:<id>", "after_sequence", "around", "50"} {
		if !strings.Contains(historyDesc, want) {
			t.Errorf("read_history guide missing %q: %q", want, historyDesc)
		}
	}
	var histSchema toolSchema
	if err := json.Unmarshal(historyRaw, &histSchema); err != nil || histSchema.Properties == nil {
		t.Fatalf("parse read_history schema: %v", err)
	}
	if got := (*histSchema.Properties)["limit"].Maximum; got != 50 {
		t.Fatalf("read_history.limit maximum = %d, want 50", got)
	}
}

func TestMCPControlledErrorsHideReconciliationPaths(t *testing.T) {
	w := httptest.NewRecorder()
	writeToolResult(w, json.RawMessage("1"), nil, domain.Problem{
		Code:         domain.Conflict,
		Message:      "请先核对",
		NativeReview: &domain.NativeReconcileReview{Paths: []string{"/private/disclosed"}},
	}, nil)
	if body := w.Body.String(); !strings.Contains(body, "请先核对") || strings.Contains(body, "disclosed") {
		t.Fatalf("unexpected MCP error body: %s", body)
	}
}
