package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const (
	piAskTurn   = `{"type":"message_end","message":{"role":"assistant","provider":"test","model":"m","stopReason":"toolUse","content":[{"type":"toolCall","name":"aw_ask_user","id":"choice"}]}}`
	piAskStart  = `{"type":"tool_execution_start","toolName":"aw_ask_user","toolCallId":"choice","args":{"method":"input","question":"导出名称"}}`
	piAskDialog = `{"type":"extension_ui_request","method":"input","id":"ui-1","title":"aw:native-1:choice","placeholder":""}`
	piAskResult = `{"type":"tool_execution_end","toolName":"aw_ask_user","toolCallId":"choice","result":{"content":[{"type":"text","text":"本月汇总"}]},"isError":false}`
	piAskNext   = `{"type":"message_start","message":{"role":"assistant","provider":"test","model":"m"}}`
	piAskStop   = `{"type":"agent_settled","aborted":true}`
)

type piRPCReply struct {
	Type, ID, Value      string
	Cancelled, Confirmed *bool
}

func questionWire(t *testing.T, events ...string) (*wire, piState, *json.Decoder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	src, input, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close(); input.Close() })
	if err := src.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	w := &wire{ctx: ctx, input: input, incoming: make(chan json.RawMessage, 26)}
	state := piState{SessionID: "native-1", SessionFile: filepath.Join(t.TempDir(), "sample.jsonl")}
	state.Model.Provider, state.Model.ID = "test", "m"
	if err := os.WriteFile(state.SessionFile, []byte("{\"type\":\"session\",\"id\":\"native-1\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w.incoming <- json.RawMessage(`{"type":"response","command":"prompt","id":"prompt","success":true,"data":{"disposition":"started"}}`)
	w.incoming <- json.RawMessage(`{"type":"agent_start"}`)
	for _, ev := range events {
		w.incoming <- json.RawMessage(ev)
	}
	return w, state, json.NewDecoder(src)
}

func TestPiQuestionOnlyAcceptsBoundDialogs(t *testing.T) {
	for _, test := range []struct {
		name, offer, start, ui string
		silent                 bool
	}{
		{"unknown-tool", piAskTurn, strings.Replace(piAskStart, "aw_ask_user", "bash", 1), piAskDialog, false},
		{"unoffered", strings.Replace(piAskTurn, "aw_ask_user", "other", 1), piAskStart, piAskDialog, false},
		{"session", piAskTurn, piAskStart, strings.Replace(piAskDialog, "native-1", "old", 1), false},
		{"other-call", piAskTurn, piAskStart, strings.Replace(piAskDialog, "choice", "sibling", 1), false},
		{"approval", piAskTurn, strings.Replace(piAskStart, "导出名称", "请允许执行命令", 1), piAskDialog, false},
		{"password", piAskTurn, strings.Replace(piAskStart, "导出名称", "请输入密码", 1), piAskDialog, false},
		{"secret-field", piAskTurn, strings.Replace(piAskStart, "\"method\"", "\"secret\":true,\"method\"", 1), piAskDialog, false},
		{"secret-ui", piAskTurn, piAskStart, strings.Replace(piAskDialog, "\"method\"", "\"isSecret\":true,\"method\"", 1), false},
		{"untrusted-prefill", piAskTurn, piAskStart, strings.Replace(piAskDialog, "\"placeholder\":\"\"", "\"prefill\":\"hidden\"", 1), false},
		{"other-method", piAskTurn, piAskStart, strings.Replace(piAskDialog, "\"input\"", "\"confirm\"", 1), false},
		{"expired", piAskTurn, piAskStart, strings.Replace(piAskDialog, "\"method\"", "\"timeout\":0,\"method\"", 1), false},
		{"notify", piAskTurn, piAskStart, strings.Replace(piAskDialog, "\"input\"", "\"notify\"", 1), true},
		{"unavailable", piAskTurn, piAskStart, piAskDialog, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			w, state, reader := questionWire(t, test.offer, test.start, test.ui, piAskStop)
			req := domain.RunRequest{Prompt: "请选择", OpenQuestion: func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
				t.Fatal("未绑定或敏感的请求进入平台")
				return domain.NativePrompt{}, nil
			}}
			if test.name == "unavailable" {
				req.OpenQuestion = nil
			}
			var receipt domain.ExecutionReceipt
			if err := runPi(w, req, state, &receipt, nil, false, nil); err != nil || receipt.State != domain.RunAborted {
				t.Fatalf("停止回执异常 %s %v", receipt.State, err)
			}
			w.input.Close()
			var request, reply piRPCReply
			if err := reader.Decode(&request); err != nil || request.Type != "prompt" {
				t.Fatalf("未启动模型轮 %v", err)
			}
			err := reader.Decode(&reply)
			if test.silent {
				if err != io.EOF {
					t.Fatalf("通知收到答复 %v", reply)
				}
			} else if err != nil || reply.ID != "ui-1" || reply.Type != "extension_ui_response" || reply.Cancelled == nil || !*reply.Cancelled || reply.Value != "" || reply.Confirmed != nil {
				t.Fatalf("请求未明确取消 %#v %v", reply, err)
			}
		})
	}
}

func TestPiQuestionReplyEvidence(t *testing.T) {
	for _, scenario := range []string{"completed", "unconfirmed", "lost", "withdrawn", "revoked", "expired", "stop", "other-tool", "mismatched", "failed", "write-error"} {
		t.Run(scenario, func(t *testing.T) {
			ui := piAskDialog
			if scenario == "expired" {
				ui = strings.Replace(ui, "\"method\"", "\"timeout\":1,\"method\"", 1)
			}
			w, state, reader := questionWire(t, piAskTurn, piAskStart, ui, ui)
			opened, claimed, closed := 0, 0, 0
			var records []domain.NativeReplyState
			req := domain.RunRequest{Prompt: "请选择", OpenQuestion: func(_ context.Context, q domain.NativeQuestion) (domain.NativePrompt, error) {
				if q.NativeSessionID != state.SessionID || q.Text != "导出名称" || len(q.Items) != 0 {
					t.Errorf("错误提问绑定 %#v", q)
				}
				opened++
				ready := make(chan struct{})
				switch scenario {
				case "expired":
					if q.ExpiresAt == nil {
						t.Error("缺少截止时间")
					} else {
						time.Sleep(time.Until(*q.ExpiresAt))
					}
				case "lost":
					close(w.incoming)
				case "stop":
					w.incoming <- json.RawMessage(piAskStop)
				case "withdrawn":
					w.incoming <- json.RawMessage(piAskResult)
					w.incoming <- json.RawMessage(piAskStop)
				case "write-error":
					w.input.Close()
				}
				close(ready)
				return domain.NativePrompt{Ready: ready, Claim: func(context.Context) (domain.NativeAnswer, error) {
					claimed++
					if scenario == "revoked" {
						return domain.NativeAnswer{}, domain.Forbidden
					}
					return domain.NativeAnswer{Text: "本月汇总"}, nil
				}, Record: func(_ context.Context, s domain.NativeReplyState) error { records = append(records, s); return nil }, Close: func() { closed++ }}, nil
			}}
			var receipt domain.ExecutionReceipt
			end := make(chan error, 1)
			go func() { end <- runPi(w, req, state, &receipt, nil, false, nil); w.input.Close() }()
			var request, reply, extra piRPCReply
			if err := reader.Decode(&request); err != nil || request.Type != "prompt" {
				t.Fatalf("请求未发送 %v", err)
			}
			received := reader.Decode(&reply)
			wantClaims := 1
			switch scenario {
			case "lost", "withdrawn", "stop", "write-error":
				if scenario != "write-error" {
					wantClaims = 0
				}
				if received != io.EOF {
					t.Fatalf("已经关闭的请求收到回复 %v", reply)
				}
			case "revoked", "expired":
				if scenario == "expired" {
					wantClaims = 0
				}
				if received != nil || reply.Cancelled == nil || !*reply.Cancelled || reply.Value != "" {
					t.Fatalf("失效问题回复 %#v %v", reply, received)
				}
				w.incoming <- json.RawMessage(piAskStop)
			default:
				if received != nil || reply.ID != "ui-1" || reply.Value != "本月汇总" || reply.Cancelled != nil {
					t.Fatalf("原话未传回原问题 %v %v", reply, received)
				}
				result := piAskResult
				switch scenario {
				case "mismatched":
					result = strings.Replace(result, "本月汇总", "未接收", 1)
				case "other-tool":
					result = strings.Replace(result, "choice", "other", 1)
				case "failed":
					result = strings.Replace(result, "false", "true", 1)
				}
				w.incoming <- json.RawMessage(result)
				if scenario != "unconfirmed" {
					w.incoming <- json.RawMessage(piAskNext)
				}
				w.incoming <- json.RawMessage(piAskStop)
			}
			err := <-end
			if scenario == "lost" && !errors.Is(err, io.ErrUnexpectedEOF) || scenario == "write-error" && err == nil || scenario != "lost" && scenario != "write-error" && err != nil {
				t.Fatalf("协议终态 %v", err)
			}
			if err := reader.Decode(&extra); err != io.EOF {
				t.Fatalf("重复响应 %#v %v", extra, err)
			}
			var want []domain.NativeReplyState
			if scenario == "completed" || scenario == "unconfirmed" {
				want = append(want, domain.NativeReceived)
			}
			if scenario == "completed" {
				want = append(want, domain.NativeResumed)
			}
			if opened != 1 || claimed != wantClaims || closed != 1 || !slices.Equal(records, want) {
				t.Fatalf("打开 %d 认领 %d 关闭 %d 进度 %v", opened, claimed, closed, records)
			}
		})
	}
}
