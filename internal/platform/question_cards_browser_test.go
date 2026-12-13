package platform_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	f.fixtureChannel(t, "其他频道", "other discussion")
	args := fmt.Sprintf(`{"task_id":%q,"idempotency_key":"question","question":"确认导出范围","items":%s}`, f.task.ID, exportQuestions)
	d := toolResponse[domain.Decision](t, f.tool(owner, domain.MemberMCPPath, "propose_task_decision", args))
	close(owner.release)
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
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验证失败 %v\n%s", err, output)
	}
	resumed := f.next(t)
	defer close(resumed.release)
	var packet struct{ Pending []domain.Message }
	if err := json.Unmarshal([]byte(resumed.request.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if resumed.identity.TaskID != f.task.ID || resumed.identity.MemberID != owner.identity.MemberID || len(packet.Pending) != 1 || packet.Pending[0].ReplyToMessageID != d.SourceMessageID {
		t.Fatal("续办轮次没有收到原任务与唯一答复")
	}
	receipts, err := f.s.DecisionReceipts(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, receipt := range receipts.Items {
		if receipt.ID == d.ID {
			count++
			if receipt.AnswerID == "" || receipt.AnswerMessageID != packet.Pending[0].ID || len(receipt.Answers) != 3 || receipt.Answers[2].Text != "日期用本地时间" {
				t.Fatal("多题答复与续办不一致")
			}
		}
	}
	if count != 1 {
		t.Fatalf("同一事项生成 %d 条回执", count)
	}
}
