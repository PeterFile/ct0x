package platform

import (
	"context"
	"testing"

	"agentworkspace/internal/domain"
)

func (s *Service) AdvanceMessageRouteForTest(ctx context.Context, scope domain.Scope, id domain.ID) error {
	intent, err := view(ctx, s, func(r domain.Reader) (domain.DispatchIntent, error) {
		return r.LatestMessageDispatch(scope, id)
	})
	if err != nil {
		return err
	}
	return s.routeUserMessage(ctx, intent)
}

func TestChatTaskActionKeepsRestrictiveSupplements(t *testing.T) {
	for _, test := range []struct {
		text string
		want string
	}{
		{"补充约束：不要修改文件。", "supplement"},
		{"补充要求：不要读取工作区。", "supplement"},
		{"不要继续修。", ""},
		{"上次说继续修改日期。现在先讲背景。", ""},
		{"@A 如果时间够，继续修改日期。", ""},
		{"上次说先别开工，现在继续修改日期。", "continue"},
		{"暂不让你接手。", ""},
		{"修到哪了？", ""},
		{"A 继续修，@B 知会一下", "continue"},
		{"@B，你接手修", "handoff"},
	} {
		msg := domain.Message{Content: test.text, TaskID: "csv"}
		if got := linkedTaskAction(msg); got != test.want {
			t.Errorf("%q selected %q, want %q", test.text, got, test.want)
		}
	}
}
