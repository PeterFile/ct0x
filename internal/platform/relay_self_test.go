package platform_test

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestRelayReturnToUser(t *testing.T) {
	t.Run("schedule", func(t *testing.T) {
		f, c := teamFixture(t, "不应调用")
		p := routinePreview(t, f, c, "请每天早上九点把销售日报发给我", "personal")
		if p.Rule.Kind != "daily" || p.Rule.Time != "09:00" || p.Timezone != "Asia/Shanghai" || p.Saved != nil {
			t.Fatal("例行任务未保留本人目标和确认要求")
		}
		if plans, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{}); err != nil || len(plans.Items) != 0 {
			t.Fatal("未批准就写入了计划", err)
		}
		assertLookupIdle(t, f)
	})
	t.Run("plan", func(t *testing.T) {
		f, c := teamFixture(t, teamResponse)
		sendTeamRequest(t, f, c.ID, "请规划一个 Bot，负责把周报发给我")
		p := teamPlanFor(t, f, c.ID)
		if p.State != domain.DirectTeamPending || len(p.Bots) == 0 || len(f.p.runs) != 1 {
			t.Fatal("规划没有保留为原聊中的待确认建议")
		}
		teamBotCount(t, f, 1)
		if chats, err := f.s.DirectChats(f.ctx, domain.PageQuery{}); err != nil || len(chats.Items) != 1 {
			t.Fatal("规划要求触发了额外交接", err)
		}
	})
}
