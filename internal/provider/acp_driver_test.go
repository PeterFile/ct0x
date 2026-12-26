package provider

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

type acpExchange struct {
	receipt domain.ExecutionReceipt
	events  []domain.ProviderEvent
	methods []string
	params  []json.RawMessage
	err     error
}

func exchangeACP(t *testing.T, spec ACPSpec, req domain.RunRequest, frames ...string) acpExchange {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	in := make(chan json.RawMessage, len(frames))
	for _, frame := range frames {
		in <- json.RawMessage(frame)
	}
	close(in)
	var got acpExchange
	event := func(e domain.ProviderEvent) error {
		got.events = append(got.events, e)
		return nil
	}
	conn := &wire{ctx: t.Context(), input: w, incoming: in}
	driver := newACPDriver(spec, conn, t.Context().Done(), req, &activitySink{event: event}, &got.receipt, event)
	result, err := driver.run(req, nil)
	got.err = err
	if result.state != "" {
		if err := driver.complete(result); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	decoder := json.NewDecoder(r)
	for {
		var msg struct {
			Method string
			Params json.RawMessage
		}
		err := decoder.Decode(&msg)
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatal(err)
		}
		got.methods = append(got.methods, msg.Method)
		got.params = append(got.params, msg.Params)
	}
}

const acpResumeInit = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}}`
const acpLoadInit = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":null}}}}`
const acpRestored = `{"jsonrpc":"2.0","id":2,"result":{}}`
const acpReplyChunk = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"saved","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"本轮"}}}}`

func TestACPResumeNegotiation(t *testing.T) {
	for _, tc := range []struct {
		method, init string
	}{
		{"session/resume", acpResumeInit},
		{"session/load", acpLoadInit},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: "saved", Prompt: "继续", ContextGeneration: "current"}
			frames := []string{tc.init}
			if tc.method == "session/load" {
				frames = append(frames,
					`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"saved","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"历史"}}}}`,
					`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"saved","update":{"sessionUpdate":"tool_call","toolCallId":"old","kind":"read","status":"completed"}}}`,
					`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"saved","update":{"sessionUpdate":"agent_thought_chunk"}}}`)
			}
			frames = append(frames, acpRestored, acpReplyChunk, acpEndPrompt)
			got := exchangeACP(t, ACPSpec{}, req, frames...)
			if got.err != nil || !slices.Equal(got.methods, []string{"initialize", tc.method, "session/prompt"}) ||
				got.receipt.State != domain.RunSucceeded || got.receipt.Text != "本轮" || got.receipt.NativeSessionID != "saved" {
				t.Fatalf("methods=%v receipt=%+v err=%v", got.methods, got.receipt, got.err)
			}
			var setup struct {
				SessionID, CWD string
				MCPServers     []acpMCPServer
			}
			var prompt struct {
				SessionID string
				Prompt    []acpText
			}
			if json.Unmarshal(got.params[1], &setup) != nil || setup.SessionID != "saved" || setup.CWD != req.CWD || setup.MCPServers == nil ||
				json.Unmarshal(got.params[2], &prompt) != nil || prompt.SessionID != "saved" || !slices.Equal(prompt.Prompt, []acpText{{Type: "text", Text: "继续"}}) {
				t.Fatal("续接未绑定原会话、工作目录、工具和本轮输入")
			}
			if len(got.events) != 2 || got.events[0].AcceptedAt == nil || got.events[0].NativeSessionID != "saved" ||
				got.events[1].Activity == nil || got.events[1].Activity.Text != "本轮" {
				t.Fatalf("unexpected events %+v", got.events)
			}
		})
	}
}

func TestACPRejectsUnboundSessions(t *testing.T) {
	for _, tc := range []struct {
		name, id, init, setup, method string
	}{
		{"unsupported", "saved", `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":false}}}`, "", ""},
		{"boolean-resume", "saved", `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":true}}}}`, "", ""},
		{"rejected", "saved", acpResumeInit, `{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"missing"}}`, "session/resume"},
		{"wrong-session", "saved", acpLoadInit, `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"other"}}`, "session/load"},
		{"null-response", "saved", acpResumeInit, `{"jsonrpc":"2.0","id":2,"result":null}`, "session/resume"},
		{"null-id", "saved", acpResumeInit, `{"jsonrpc":"2.0","id":2,"result":{"sessionId":null}}`, "session/resume"},
		{"new-claim", "", acpResumeInit, `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"id-secret-claim"}}`, "session/new"},
		{"new-token", "", acpResumeInit, `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"id-secret-mcp"}}`, "session/new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: tc.id, Prompt: "继续", ClaimToken: "secret-claim", MCPToken: "secret-mcp"}
			want := []string{"initialize"}
			if tc.method != "" {
				want = append(want, tc.method)
			}
			got := exchangeACP(t, ACPSpec{}, req, tc.init, tc.setup, acpEndPrompt)
			if got.err == nil || !slices.Equal(got.methods, want) || got.receipt.NativeSessionID != "" || len(got.events) != 0 {
				t.Fatalf("methods=%v receipt=%+v err=%v", got.methods, got.receipt, got.err)
			}
		})
	}
}

func TestACPCompactRequiresSessionConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		completed    bool
	}{
		{"confirmed", `{"sessionId":"saved","status":"completed"}`, true},
		{"foreign", `{"sessionId":"other","status":"completed"}`, false},
		{"missing", `{"status":"completed"}`, false},
		{"incomplete", `{"sessionId":"saved","status":"pending"}`, false},
		{"chat", `{"stopReason":"end_turn"}`, false},
		{"text", `"completed"`, false},
		{"duplicate", `{"sessionId":"saved","status":"failed","status":"completed"}`, false},
		{"disconnected", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: "saved", Model: "do-not-change"}
			frames := []string{acpResumeInit, acpRestored, acpReplyChunk}
			if tc.result != "" {
				frames = append(frames, `{"jsonrpc":"2.0","id":3,"result":`+tc.result+`}`)
			}
			got := exchangeACP(t, ACPSpec{CompactMethod: "_example/compact"}, req, frames...)
			if !slices.Equal(got.methods, []string{"initialize", "session/resume", "_example/compact"}) || string(got.params[2]) != `{"sessionId":"saved"}` ||
				len(got.events) != 0 || got.receipt.Text != "" || got.receipt.AcceptedAt != nil {
				t.Fatalf("methods=%v receipt=%+v events=%+v", got.methods, got.receipt, got.events)
			}
			if tc.completed {
				if got.err != nil || got.receipt.State != domain.RunSucceeded || got.receipt.NativeSessionID != "saved" {
					t.Fatalf("receipt=%+v err=%v", got.receipt, got.err)
				}
			} else if got.err == nil || got.receipt.State != domain.RunUnknown {
				t.Fatalf("unconfirmed compaction receipt=%+v err=%v", got.receipt, got.err)
			}
		})
	}
}

func TestACPRejectsForeignSessionReceipts(t *testing.T) {
	for _, tc := range []struct {
		method, model, setup, reply string
	}{
		{"session/prompt", "", acpRestored, `{"jsonrpc":"2.0","id":3,"result":{"sessionId":"foreign","stopReason":"end_turn"}}`},
		{"session/set_config_option", "two",
			`{"jsonrpc":"2.0","id":2,"result":{"configOptions":[{"id":"model","type":"select","currentValue":"one","options":[{"value":"two"}]}]}}`,
			`{"jsonrpc":"2.0","id":3,"result":{"sessionId":"foreign","configOptions":[{"id":"model","type":"select","currentValue":"two","options":[{"value":"two"}]}]}}`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: "saved", Prompt: "继续", Model: tc.model}
			got := exchangeACP(t, ACPSpec{}, req, acpResumeInit, tc.setup, tc.reply)
			if !errors.Is(got.err, domain.Unavailable) || !slices.Equal(got.methods, []string{"initialize", "session/resume", tc.method}) || got.receipt.NativeSessionID != "" || len(got.events) != 0 {
				t.Fatalf("methods=%v receipt=%+v err=%v", got.methods, got.receipt, got.err)
			}
		})
	}
}

func TestACPEvidenceStopsAtPromptDispatch(t *testing.T) {
	req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: "saved", Prompt: "继续"}
	setup := exchangeACP(t, ACPSpec{}, req, acpResumeInit)
	if setup.err == nil || setup.receipt.WriteEvidence != domain.WriteInputNotSent || !slices.Equal(setup.methods, []string{"initialize", "session/resume"}) {
		t.Fatalf("恢复失败时的派发记录不正确 %v, %v, %v", setup.methods, setup.receipt.WriteEvidence, setup.err)
	}
	ambiguous := exchangeACP(t, ACPSpec{}, req, acpResumeInit, acpRestored)
	if ambiguous.err == nil || ambiguous.receipt.WriteEvidence != "" || !slices.Equal(ambiguous.methods, []string{"initialize", "session/resume", "session/prompt"}) {
		t.Fatalf("不能将输入已发送但未收到回执的运行判定为安全 %v, %v, %v", ambiguous.methods, ambiguous.receipt.WriteEvidence, ambiguous.err)
	}
}

func TestACPConfigurationWithoutAcknowledgementNeedsReview(t *testing.T) {
	req := domain.RunRequest{CWD: t.TempDir(), NativeSessionID: "saved", Prompt: "继续", Model: "two"}
	got := exchangeACP(t, ACPSpec{}, req, acpResumeInit, `{"jsonrpc":"2.0","id":2,"result":{"configOptions":[{"id":"model","type":"select","currentValue":"one","options":[{"value":"two"}]}]}}`)
	if got.err == nil || got.receipt.WriteEvidence != "" || !slices.Equal(got.methods, []string{"initialize", "session/resume", "session/set_config_option"}) {
		t.Fatalf("未确认的会话设置必须保留核对 %v, %v, %v", got.methods, got.receipt.WriteEvidence, got.err)
	}
}
