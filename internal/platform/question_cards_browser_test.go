package platform_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestQuestionCardsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_QUESTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_QUESTION_E2E=1 运行浏览器验收")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	args := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"question","question":"确认导出范围","items":%s}`, f.task.ID, exportQuestions)
	d := toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", args))
	close(owner.release)
	receipt := runQuestionCardsBrowser(t, f, d)
	resumed := f.next(t)
	defer close(resumed.release)
	var packet struct{ Pending []domain.Message }
	if err := json.Unmarshal([]byte(resumed.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if resumed.identity.TaskID != f.task.ID || resumed.identity.MemberID != owner.identity.MemberID || len(packet.Pending) != 1 ||
		packet.Pending[0].ID != receipt.AnswerMessageID || packet.Pending[0].ReplyToMessageID != d.SourceMessageID {
		t.Fatal("续办轮次没有收到原任务与唯一答复")
	}
}

func TestNativeQuestionCardsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_QUESTION_E2E") != "1" {
		t.Skip("设置 AW_RUN_QUESTION_E2E=1 运行浏览器验收")
	}
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	defer close(owner.release)
	question := nativeInput(t, f, owner)
	question.Text = "确认导出范围"
	if err := json.Unmarshal([]byte(exportQuestions), &question.Items); err != nil {
		t.Fatal(err)
	}
	prompt, d := nativePrompt(t, f, owner, question)
	defer prompt.Close()
	receipt := runQuestionCardsBrowser(t, f, d)
	awaitNative(t, prompt)
	answer, err := prompt.Claim(f.ctx)
	if err != nil || answer.Text != receipt.AnswerText || !reflect.DeepEqual(answer.Answers, receipt.Answers) {
		t.Fatalf("原轮领取的答复与回执不符 %v", err)
	}
	for _, state := range []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed} {
		if err := prompt.Record(f.ctx, state); err != nil {
			t.Fatal(err)
		}
	}
	noNativeWake(t, f, receipt)
}

func runQuestionCardsBrowser(t *testing.T, f collaborationFixture, d domain.Decision) domain.Decision {
	t.Helper()
	f.fixtureChannel(t, "其他频道", "other discussion")
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "question-cards")
	cmd.Dir = os.Getenv("AW_QUESTION_EVIDENCE")
	if cmd.Dir == "" {
		cmd.Dir = t.TempDir()
	}
	if d.Question.Action == domain.NativeReply {
		cmd.Dir = filepath.Join(cmd.Dir, "native")
	}
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验证失败 %v\n%s", err, output)
	}
	receipts, err := f.s.DecisionReceipts(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var saved domain.Decision
	for _, receipt := range receipts.Items {
		if receipt.ID == d.ID {
			if saved.ID != "" {
				t.Fatal("同一事项出现多条回执")
			}
			saved = receipt
		}
	}
	if saved.AnswerID == "" || saved.AnswerMessageID == "" || len(saved.Answers) != 3 || saved.Answers[2].Text != "日期用本地时间" {
		t.Fatal("多题答复与回执不一致")
	}
	return saved
}
