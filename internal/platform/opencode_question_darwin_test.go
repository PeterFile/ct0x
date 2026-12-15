package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

type openCodeQuestionRunner struct {
	*provider.Provider
}

func (r openCodeQuestionRunner) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	status, err := r.ProbeProvider(ctx, "opencode")
	return []domain.ProviderStatus{status}, err
}

func TestOpenCodeHeadlessQuestionResumesOnce(t *testing.T) {
	if os.Getenv("AW_RUN_OPENCODE_QUESTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_OPENCODE_QUESTION_E2E=1 使用本机 OpenCode 验证平台提问")
	}
	for _, mode := range []string{"allow", "deny"} {
		t.Run(mode, func(t *testing.T) { openCodeQuestionRoundTrip(t, mode) })
	}
}

func openCodeQuestionRoundTrip(t *testing.T, mode string) {
	const tool = "aw_member_propose_task_decision"
	var asked, received, answered atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
			Tools []struct{ Function struct{ Name string } }
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "export" {
			http.Error(w, "无效的模型请求", http.StatusBadRequest)
			return
		}
		var platform, native, reply, result bool
		for _, t := range body.Tools {
			platform = platform || t.Function.Name == tool
			native = native || t.Function.Name == "question"
		}
		for _, m := range body.Messages {
			reply = reply || m.Role == "user" && strings.Contains(string(m.Content), "保留表头")
			result = result || m.Role == "tool" && strings.Contains(string(m.Content), "导出选项")
		}
		delta := map[string]any{"role": "assistant", "content": "导出说明"}
		finish := "stop"
		if len(body.Tools) > 0 {
			if native != (mode == "allow") || !platform {
				t.Errorf("可见原生问题=%t，平台提问=%t", native, platform)
			}
			switch {
			case reply:
				answered.Add(1)
				delta["content"] = "已按回答保留表头"
			case result:
				received.Add(1)
				delta["content"] = "等你选择"
			case platform && asked.Add(1) == 1:
				args := fmt.Sprintf(`{"idempotency_key":"opencode-export","question":"导出选项","items":%s}`, exportQuestions)
				delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
					"index": 0, "id": "call_export", "type": "function", "function": map[string]string{"name": tool, "arguments": args},
				}}}
				finish = "tool_calls"
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []any{map[string]any{"index": 0, "delta": delta}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
			payload, _ := json.Marshal(map[string]any{"id": "oc", "object": "chat.completion.chunk", "created": 1, "model": body.Model, "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", payload)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()

	root := t.TempDir()
	t.Setenv("HOME", root)
	for _, area := range []string{"CONFIG", "DATA", "STATE", "CACHE"} {
		t.Setenv("XDG_"+area+"_HOME", filepath.Join(root, area))
	}
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "DEEPSEEK_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(name, "")
	}
	cfg := filepath.Join(root, "CONFIG", "opencode")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"model":"local/export","permission":{"*":"deny","question":%q,"aw_member_propose_task_decision":"allow"},"providers":{"local":{"name":"本地","package":"@opencode/ai/providers/openai-compatible","settings":{"apiKey":"fixture","baseURL":%q},"models":{"export":{"name":"export","limit":{"context":16000,"output":2000},"capabilities":{"toolCall":true}}}}}}`, mode, model.URL+"/v1")
	if err := os.WriteFile(filepath.Join(cfg, "opencode.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	runner := openCodeQuestionRunner{provider.New("", "", t.TempDir())}
	s, _ := prepareGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, runner))
	f, owner := genericEvidenceMember(t, s, "opencode")
	member := owner.MemberInput
	member.Tools = []domain.ToolName{domain.ToolProposeTaskDecision}
	if _, err := s.SaveMember(f.ctx, f.scope, owner.ID, member, key("allow-question")); err != nil {
		t.Fatal(err)
	}
	f.startLegacyChannel(t)
	f.message(t, domain.MessageInput{Content: "请确认导出范围", RecipientMemberIDs: []domain.ID{owner.ID}}, key("send-export"))
	wait := func(count int) domain.AgentRun {
		t.Helper()
		for end := time.Now().Add(70 * time.Second); time.Now().Before(end); {
			runs, err := s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if len(runs.Items) == count {
				run := runs.Items[0]
				switch run.State {
				case domain.RunSucceeded:
					return run
				case domain.RunStarting, domain.RunRunning:
				default:
					t.Fatalf("OpenCode 运行状态 %s", run.State)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("未收到第 %d 次运行的回执", count)
		return domain.AgentRun{}
	}
	first := wait(1)
	pending, err := s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || asked.Load() != 1 || received.Load() != 1 {
		t.Fatalf("平台待答 %d，提问 %d，模型收到回执 %d，错误 %v", len(pending.Items), asked.Load(), received.Load(), err)
	}
	q := pending.Items[0]
	if q.AuthorTurnID != first.ID || q.OwnerMemberID != owner.ID || q.Question.Action == domain.NativeReply || len(q.Question.Items) != 3 {
		t.Fatal("问题来源或题目不匹配")
	}
	api := libraryAPI(t, f)
	answer := func(k string) domain.Decision {
		return libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(q.ID)+"/answer", k, "", domain.AnswerInput{Version: q.Version, Text: "保留表头"}), http.StatusOK)
	}
	saved := answer("chat-export")
	if retry := answer("inbox-export"); saved.AnswerID == "" || retry.AnswerID != saved.AnswerID || retry.AnswerMessageID != saved.AnswerMessageID {
		t.Fatal("重答产生了重复答复")
	}
	second := wait(2)
	if second.ID == first.ID || second.Trigger == nil || second.Trigger.ID != saved.AnswerMessageID || second.Reply == nil || second.Reply.Content != "已按回答保留表头" || answered.Load() != 1 {
		t.Fatalf("原成员未按已存答复续办，模型收到答复 %d 次", answered.Load())
	}
}
