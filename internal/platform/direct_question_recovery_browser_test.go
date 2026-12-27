package platform_test

import (
	"context"
	"os"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDirectQuestionRecoveryBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_QUESTIONS_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_QUESTIONS_E2E=1 验证私聊单次操作丢回执后核对")
	}
	var starts, claims atomic.Int32
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if starts.Add(1) != 1 || req.OpenQuestion == nil {
			t.Error("原生操作重复执行或提问入口缺失")
			return ""
		}
		prompt, err := req.OpenQuestion(ctx, domain.NativeQuestion{Key: "permission-1", NativeSessionID: "native-" + string(req.SessionID), Text: "git diff --stat", Permission: true})
		if err != nil {
			t.Error(err)
			return ""
		}
		defer prompt.Close()
		select {
		case <-ctx.Done():
			return ""
		case <-prompt.Ready:
		}
		answer, err := prompt.Claim(ctx)
		if err != nil || answer.Permission != domain.AllowOnce || claims.Add(1) != 1 {
			t.Errorf("未取得唯一一次临时授权，错误 %v", err)
			return ""
		}
		for _, state := range []domain.NativeReplyState{domain.NativeReceived, domain.NativeResumed} {
			if err := prompt.Record(ctx, state); err != nil {
				t.Error(err)
				return ""
			}
		}
		return "已核对本次变更。"
	})
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "变更试验", RootPath: t.TempDir(), CreateDefaultChannel: true}, key("temporary-project"))
	if err != nil {
		t.Fatal(err)
	}
	c := f.directChat(t, f.documentBot(t, "林星"), project.ID, "校对变更")
	f.directSend(t, c.ID, "核对本次变更")
	waitFor(t, func() bool {
		pending, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{})
		return err == nil && len(pending.Items) == 1
	})
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_QUESTIONS_EVIDENCE"), "direct-question-recovery")
	chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(chats.Items) != 1 || chats.Items[0].ID != c.ID || !chats.Items[0].ReadOnly {
		t.Fatal("项目删除后私聊未保留为只读记录", err)
	}
	page, err := f.s.DecisionReceipts(f.ctx, domain.Scope{}, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].AnswerProgress != domain.AnswerResumed || page.Items[0].Question.Facts != "" || starts.Load() != 1 || claims.Load() != 1 {
		t.Fatalf("临时授权没有唯一的已恢复回执，执行 %d 次，领取 %d 次，错误 %v", starts.Load(), claims.Load(), err)
	}
}
