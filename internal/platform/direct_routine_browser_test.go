package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNaturalRoutineBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_ROUTINE_E2E") != "1" {
		t.Skip("设置 AW_RUN_ROUTINE_E2E=1 验证自然语言定时工作")
	}
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.SystemPrompt, "one private schedule request") {
			if !req.SingleUse || req.NativeSessionID != "" || req.OpenQuestion != nil || strings.Contains(req.Prompt, "销售日报") {
				t.Error("复杂提案混入其他轮次")
			}
			return complexPlan
		}
		if strings.Contains(req.SystemPrompt, "create_team") {
			return `{"reply":"已整理今日销售数据。","proposal":{"kind":"create_team","bots":[{"name":"销售专员","role":"整理销售数据"}]}}`
		}
		return "已核对本周花卉进货与销售记录。"
	})
	bot := f.documentBot(t, "茉莉")
	if _, err := f.s.SetPrimaryBot(f.ctx, bot, key("primary")); err != nil {
		t.Fatal(err)
	}
	c := f.directChat(t, bot, "", "花店例行工作")
	f.directChat(t, bot, "", "另一家花店")
	runChatBrowser(t, f.s, os.Getenv("AW_ROUTINE_EVIDENCE"), "natural-routine")
	plans, err := f.s.BotSchedules(f.ctx, bot, domain.PageQuery{})
	if err != nil || len(plans.Items) != 1 {
		t.Fatalf("确认只应产生一项计划，实际 %d 条，错误 %v", len(plans.Items), err)
	}
	p := plans.Items[0]
	if p.Target.DirectChatID != c.ID || p.Title != "销售日报" || p.Version != 2 || p.Rule.Timezone != "Asia/Shanghai" || p.Rule.Time != "15:00" || p.Target.Content != "汇总销售日报" {
		t.Fatalf("目标、时区或更新结果错误 %+v", p)
	}
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 100}})
	if err != nil {
		t.Fatal(err)
	}
	var notices, suggestions, dismissed int
	for _, m := range h.Items {
		if m.RoutineNotice {
			notices++
		}
		if m.HasRoutine {
			routine, err := f.s.DirectRoutine(f.ctx, c.ID, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if routine.Suggested {
				suggestions++
			}
			if routine.State == "dismissed" {
				dismissed++
			}
		}
	}
	if notices != 2 || suggestions != 1 || dismissed != 2 {
		t.Fatalf("通知 %d 条，建议 %d 条，忽略 %d 条", notices, suggestions, dismissed)
	}
}
