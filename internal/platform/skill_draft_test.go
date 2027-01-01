package platform_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceSkillDraftUsesSinglePrivateTurn(t *testing.T) {
	const response = "# check-list\n\n检查引用。\n\n核对每一项引用和出处。提交修改前征得用户确认。"
	f, c := teamFixture(t, response)
	bots := teamBotCount(t, f, 1)
	input := domain.SkillDraftRequest{BotID: c.BotID, BotVersion: bots[0].UpdatedAt.Add(-time.Second), Title: "技能草稿", Description: "每天九点检查资料，汇总后发送"}
	if _, err := f.s.DraftSkill(f.ctx, input, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("Bot 已更新时不得自动生成 %v", err)
	}
	input.BotVersion = bots[0].UpdatedAt
	if got := libraryRequest(t, libraryAPI(t, f), "POST", "/api/v1/skill-drafts", "unverified", "", input); got.Code != 403 {
		t.Fatalf("缺少本机来源证明 %d", got.Code)
	}
	job, err := f.s.DraftSkill(f.ctx, input, key("generate"))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.s.DraftSkill(f.ctx, input, key("generate")); err != nil || again != job {
		t.Fatalf("重复请求未返回原私聊 %v %v", again, err)
	}
	run := nextRun(t, f.p)
	if !run.SingleUse || run.OpenQuestion != nil || !strings.Contains(run.Prompt, "skill author") || !strings.Contains(run.Prompt, input.Description) || strings.Contains(run.Prompt, "references") {
		t.Fatalf("未隔离草稿请求 %s", run.Prompt)
	}
	state := f.directState(t, job.ChatID, domain.RunSucceeded)
	if state.TurnID != job.TurnID || state.MessageID == "" {
		t.Fatalf("草稿结果与原操作不符 %v", state)
	}
	history, err := f.s.DirectHistory(f.ctx, job.ChatID, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || history.Items[0].Content != response || history.Items[0].HasRoutine || history.Items[0].HasTeamPlan {
		t.Fatalf("私聊未保留实际草稿 %v %v", history, err)
	}
	page, err := f.s.InstalledSkills(f.ctx, "check-list", domain.PageQuery{})
	if err != nil || len(page.Items) > 0 {
		t.Fatalf("预览不得创建技能 %v %v", page, err)
	}
}

func TestWorkspaceSkillDraftBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SKILL_ACCESS_E2E") != "1" {
		t.Skip("设置 AW_RUN_SKILL_ACCESS_E2E=1 检查技能起草、确认、使用范围和启停")
	}
	f, c := teamFixture(t, "# check-list\n\n检查引用。\n\n核对每一项引用和出处。提交修改前征得用户确认。")
	runChatBrowser(t, f.s, os.Getenv("AW_SKILL_ACCESS_EVIDENCE"), "skill-access")
	items, err := f.s.InstalledSkills(f.ctx, "check-list", domain.PageQuery{})
	if err != nil || len(items.Items) != 1 || len(f.p.runs) != 1 {
		t.Fatalf("生成不应多次执行或安装 %v %v", items, err)
	}
	access := items.Items[0].Access
	if access == nil || access.Disabled || access.Removed || len(access.BotIDs) != 1 || access.BotIDs[0] != c.BotID || access.Version != 3 {
		t.Fatalf("重新启用未保留指定 Agent 范围 %v", access)
	}
}
