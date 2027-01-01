package platform_test

import (
	"agentworkspace/internal/domain"
	"testing"
)

func TestNaturalLocalPreview(t *testing.T) {
	f, c := teamFixture(t, "普通模型回答")
	source := sendTeamRequest(t, f, c.ID, "请在美东时间每个工作日早上九点汇总销售日报")
	h, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{AfterSequence: source.Sequence})
	if err != nil || len(h.Items) != 1 || h.Items[0].SourceKind != domain.SourcePlatform {
		t.Fatalf("明确请求应先产生平台提案，实际消息 %d，错误 %v", len(h.Items), err)
	}
	list, err := f.s.BotSchedules(f.ctx, c.BotID, domain.PageQuery{})
	if err != nil || len(list.Items) != 0 {
		t.Fatal("确认前已有实际计划", err)
	}
}
