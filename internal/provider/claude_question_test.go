package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const claudeAskOffer = `{"type":"assistant","session_id":"ask-session","parent_tool_use_id":null,"message":{"id":"msg-1","role":"assistant","content":[{"type":"tool_use","name":"AskUserQuestion","id":"tool-1","input":` + claudeQuestionBody + `}]}}`
const claudeAskRequest = `{"type":"control_request","request_id":"request-1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","tool_use_id":"tool-1","requires_user_interaction":true,"input":` + claudeQuestionBody + `}}`
const claudeAskCancel = `{"type":"control_cancel_request","request_id":"request-1"}`
const claudeAskEnd = `{"type":"result","session_id":"ask-session","subtype":"success","result":"完成"}`

func claudeQuestionPipe(t *testing.T) (*claudeConnection, *json.Decoder) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	t.Cleanup(func() { cancel(); r.Close(); w.Close() })
	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	c := &claudeConnection{
		w: &wire{ctx: ctx, input: w, incoming: make(chan json.RawMessage, 12)},
		accept: func(session string) error {
			if session != "ask-session" {
				return domain.PreconditionFailed
			}
			return nil
		},
	}
	c.w.incoming <- json.RawMessage(`{"type":"system","subtype":"init","session_id":"ask-session"}`)
	return c, json.NewDecoder(r)
}

func TestClaudeQuestionOnlyAllowsMatchedControl(t *testing.T) {
	for _, tt := range []struct {
		name, from, to string
		both           bool
	}{
		{"command", "AskUserQuestion", "Bash", false},
		{"subagent", `"input":`, `"agent_id":"child","input":`, false},
		{"permission", `"input":`, `"permission_suggestions":[],"input":`, false},
		{"not-interactive", "true", "false", false},
		{"mismatched-tool", "tool-1", "tool-2", false},
		{"mismatched-session", `"request":`, `"session_id":"foreign","request":`, false},
		{"changed-option", "CSV", "TSV", false},
		{"same-question", "选择编码？", "选择格式？", true},
		{"same-label", "JSON", "CSV", true},
		{"secret-field", `"header":"格式"`, `"isSecret":true,"header":"格式"`, true},
		{"secret-text", "选择编码？", "请输入账号密码", true},
		{"permission-text", "选择编码？", "是否允许执行这个命令？", true},
		{"resolved-offer", "", "", false},
		{"ambiguous-offer", "", "", false},
		{"ambiguous-field", `"header":"格式"`, `"header":"原冒名","header":"格式"`, true},
		{"secret-token", "选择编码？", "claim-xyz", true},
		{"secret-mcp", "便于排序", "mcp-token-xyz", true},
		{"no-access", "", "", false},
		{"nested-offer", "", "", false},
		{"foreign-offer", "", "", false},
		{"no-offer", "", "", false},
		{"resumed-elsewhere", "", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, read := claudeQuestionPipe(t)
			request, offer := claudeAskRequest, claudeAskOffer
			if tt.from != "" {
				request = strings.Replace(request, tt.from, tt.to, 1)
				if tt.both {
					offer = strings.Replace(offer, tt.from, tt.to, 1)
				}
			}
			if tt.name == "nested-offer" {
				offer = strings.Replace(offer, "null", `"subagent"`, 1)
			}
			if tt.name == "foreign-offer" {
				offer = strings.Replace(offer, "ask-session", "foreign", 1)
			}
			if tt.name != "no-offer" {
				c.w.incoming <- json.RawMessage(offer)
			}
			if tt.name == "resolved-offer" {
				c.w.incoming <- json.RawMessage(`{"type":"user","session_id":"ask-session","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","is_error":true}]}}`)
			}
			if tt.name == "ambiguous-offer" {
				c.w.incoming <- json.RawMessage(strings.Replace(offer, "CSV", "TSV", 1))
			}
			c.w.incoming <- json.RawMessage(request)
			c.w.incoming <- json.RawMessage(claudeAskEnd)
			close(c.w.incoming)
			opened := 0
			req := domain.RunRequest{Prompt: "test", MCPToken: "mcp-token-xyz", ClaimToken: "claim-xyz"}
			if tt.name == "resumed-elsewhere" {
				req.NativeSessionID = "other"
			}
			if tt.name != "no-access" {
				req.OpenQuestion = func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
					opened++
					return domain.NativePrompt{}, domain.Invalid
				}
			}
			out, err := c.runTurn(req)
			c.w.input.Close()
			var user json.RawMessage
			if tt.name == "resumed-elsewhere" {
				if !errors.Is(err, protocolError) || opened != 0 || c.accepted || out.accepted || read.Decode(&user) != nil || !errors.Is(read.Decode(&user), io.EOF) {
					t.Fatalf("错误会话未在提问前中断，opened=%d state=%v err=%v", opened, out.state, err)
				}
				return
			}
			var reply struct {
				Response struct {
					ID       string `json:"request_id"`
					Response struct {
						Behavior     string
						UpdatedInput json.RawMessage
					}
				}
			}
			want := domain.RunSucceeded
			if tt.name == "command" {
				want = domain.RunFailed
				if out.reason != approvalBlocked {
					t.Error("没有说明原生确认受阻")
				}
			}
			if err != nil || out.state != want || opened != 0 || read.Decode(&user) != nil || read.Decode(&reply) != nil ||
				reply.Response.ID != "request-1" || reply.Response.Response.Behavior != "deny" || reply.Response.Response.UpdatedInput != nil {
				t.Fatalf("错误或无权请求未拒绝，opened=%d state=%v err=%v", opened, out.state, err)
			}
		})
	}
}

func TestClaudeQuestionCancellationAndDisconnect(t *testing.T) {
	for _, scenario := range []string{"concurrent-cancel", "cancel-during-claim", "closed", "session-changed", "conflict", "invalid-option", "timeout", "write-failed", "early-result"} {
		t.Run(scenario, func(t *testing.T) {
			c, read := claudeQuestionPipe(t)
			c.w.incoming <- json.RawMessage(claudeAskOffer)
			c.w.incoming <- json.RawMessage(claudeAskRequest)
			opened, claimed, closed, recorded := 0, 0, 0, 0
			ready := make(chan struct{})
			close(ready)
			req := domain.RunRequest{Prompt: "test", OpenQuestion: func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
				opened++
				switch scenario {
				case "concurrent-cancel":
					c.w.incoming <- json.RawMessage(claudeAskCancel)
					c.w.incoming <- json.RawMessage(claudeAskRequest)
					c.w.incoming <- json.RawMessage(claudeAskEnd)
				case "closed":
					close(c.w.incoming)
				case "early-result":
					c.w.incoming <- json.RawMessage(claudeAskEnd)
				case "session-changed":
					c.w.incoming <- json.RawMessage(`{"type":"system","subtype":"init","session_id":"other"}`)
				case "conflict":
					c.w.incoming <- json.RawMessage(strings.Replace(claudeAskRequest, "AskUserQuestion", "Bash", 1))
				}
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
					claimed++
					switch scenario {
					case "timeout":
						c.w.incoming <- json.RawMessage(claudeAskEnd)
						return domain.NativeAnswer{}, domain.PreconditionFailed
					case "write-failed":
						c.w.input.Close()
					case "cancel-during-claim":
						c.w.incoming <- json.RawMessage(claudeAskCancel)
						c.w.incoming <- json.RawMessage(claudeAskEnd)
					case "invalid-option":
						return domain.NativeAnswer{Answers: []domain.QuestionAnswer{
							{QuestionID: q.Items[0].ID, OptionIDs: []domain.ID{"not-a-choice"}},
							{QuestionID: q.Items[1].ID, Text: "中文"},
						}}, nil
					}
					return domain.NativeAnswer{Text: "不应写入"}, nil
				}, Record: func(context.Context, domain.NativeReplyState) error { recorded++; return nil }, Close: func() { closed++ }}, nil
			}}
			_, err := c.runTurn(req)
			c.w.input.Close()
			var user, response json.RawMessage
			if read.Decode(&user) != nil {
				t.Fatal("未开始原轮")
			}
			replyErr := read.Decode(&response)
			if scenario == "timeout" {
				if replyErr != nil || !strings.Contains(string(response), `"behavior":"deny"`) {
					t.Fatal("过期问题未拒绝")
				}
			} else if !errors.Is(replyErr, io.EOF) {
				t.Fatal("已撤回或不匹配的请求仍然回传了用户输入")
			}
			wantClaim := 0
			switch scenario {
			case "timeout", "write-failed", "cancel-during-claim", "invalid-option":
				wantClaim = 1
			}
			if opened != 1 || claimed != wantClaim || closed != 1 || recorded != 0 || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("未及时释放或错误确认，opened=%d claimed=%d closed=%d recorded=%d err=%v", opened, claimed, closed, recorded, err)
			}
		})
	}
}

func TestClaudeQuestionProgressUsesEcho(t *testing.T) {
	for _, scenario := range []string{"success", "lost", "mismatch", "foreign", "tool-failed", "cancel-after-send", "interrupted", "cache-error", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			c, read := claudeQuestionPipe(t)
			c.w.incoming <- json.RawMessage(claudeAskOffer)
			c.w.incoming <- json.RawMessage(claudeAskRequest)
			c.w.incoming <- json.RawMessage(claudeAskRequest)
			var states []domain.NativeReplyState
			opened, claimed, closed := 0, 0, 0
			req := domain.RunRequest{Prompt: "test", OpenQuestion: func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
				opened++
				ready := make(chan struct{})
				close(ready)
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
					claimed++
					return domain.NativeAnswer{Answers: []domain.QuestionAnswer{{QuestionID: q.Items[0].ID, Text: "自定义"}, {QuestionID: q.Items[1].ID, OptionIDs: []domain.ID{q.Items[1].Options[0].ID}}}}, nil
				}, Record: func(_ context.Context, s domain.NativeReplyState) error { states = append(states, s); return nil }, Close: func() { closed++ }}, nil
			}}
			done := make(chan struct{})
			var out claudeTurnResult
			var err error
			go func() { defer close(done); out, err = c.runTurn(req) }()
			var user json.RawMessage
			var reply struct {
				Response struct {
					RequestID string `json:"request_id"`
					Response  struct {
						Behavior     string
						UpdatedInput json.RawMessage
					}
				}
			}
			if read.Decode(&user) != nil || read.Decode(&reply) != nil || reply.Response.RequestID != "request-1" || reply.Response.Response.Behavior != "allow" || !strings.Contains(string(reply.Response.Response.UpdatedInput), `"选择格式？":"自定义"`) {
				t.Fatal("答复未按原控制请求写回")
			}
			echo := `{"type":"user","session_id":"ask-session","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","is_error":false}]},"tool_use_result":` + string(reply.Response.Response.UpdatedInput) + `}`
			var want []domain.NativeReplyState
			switch scenario {
			case "mismatch":
				echo = strings.Replace(echo, "自定义", "无关答复", 1)
			case "foreign":
				echo = strings.Replace(echo, "ask-session", "other", 1)
			case "tool-failed":
				echo = strings.Replace(echo, `"is_error":false`, `"is_error":true`, 1)
			case "cancel-after-send":
				c.w.incoming <- json.RawMessage(claudeAskCancel)
			case "cache-error", "lost":
				echo = ""
			case "interrupted":
				want = []domain.NativeReplyState{domain.NativeReceived}
			default:
				want = []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed}
			}
			if echo != "" {
				c.w.incoming <- json.RawMessage(echo)
			}
			if scenario == "duplicate" {
				c.w.incoming <- json.RawMessage(echo)
				c.w.incoming <- json.RawMessage(claudeAskRequest)
			}
			switch scenario {
			case "lost":
			case "interrupted", "cache-error":
				c.w.incoming <- json.RawMessage(`{"type":"result","session_id":"ask-session","subtype":"error_during_execution","is_error":true,"result":"prompt_cache_key"}`)
			default:
				c.w.incoming <- json.RawMessage(claudeAskEnd)
			}
			close(c.w.incoming)
			<-done
			c.w.input.Close()
			if opened != 1 || claimed != 1 || closed != 1 || out.promptCacheRejected || !slices.Equal(states, want) || !errors.Is(read.Decode(&user), io.EOF) {
				t.Fatalf("原生答复重复或回执不实，opened=%d claimed=%d closed=%d progress=%v err=%v", opened, claimed, closed, states, err)
			}
		})
	}
}
