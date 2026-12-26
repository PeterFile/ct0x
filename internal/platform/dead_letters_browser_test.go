package platform_test

import (
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestDeadLettersBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DEAD_LETTERS_E2E") != "1" {
		t.Skip("设置 AW_RUN_DEAD_LETTERS_E2E=1 验证重启后从两个页面重放同一条死信")
	}
	f := newFixture(t)
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "库存核对员", ProviderID: "absent"}, key("offline"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	msg := f.message(t, domain.MessageInput{Content: "请核对周五的出库数量", RecipientMemberIDs: []domain.ID{member.ID}}, key("check shipment")).Message
	failed := routeMessage(t, f, msg.ID, domain.MessageRouteUnavailable)
	if len(failed.Route.DeliveryOutcomes) != 1 || failed.Route.DeliveryOutcomes[0].Status != domain.DeliveryOutcomeRecipientUnavailable || len(f.p.runs) != 0 {
		t.Fatalf("离线成员收到消息或未留下失败原因：%+v", failed.Route)
	}

	reopenFixture(t, &f)
	member.ProviderID = "test"
	if _, err := f.s.SaveMember(f.ctx, f.scope, member.ID, member.MemberInput, key("online")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_DEAD_LETTERS_E2E_EVIDENCE"), "dead-letters")
	if runInput(t, nextRun(t, f.p)) != msg.Content {
		t.Fatal("重放没有交付完整原文")
	}
	waitProviderRun(t, f, member.ID, domain.RunSucceeded)

	reopenFixture(t, &f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SourceKinds: []domain.SourceKind{domain.SourceUser}})
	if err != nil || len(history.Items) != 1 || history.Items[0].ID != msg.ID || history.Items[0].Content != msg.Content {
		t.Fatalf("重放后应只保留一条原消息，消息数 %d，错误 %v", len(history.Items), err)
	}
	route := history.Items[0].Route
	runs, err := f.s.AgentRuns(f.ctx, f.scope, member.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || len(f.p.runs) != 0 {
		t.Fatalf("再次重启后应只运行一次，运行数 %d，额外调用 %d，错误 %v", len(runs.Items), len(f.p.runs), err)
	}
	run := runs.Items[0]
	if run.Trigger == nil || run.Trigger.ID != msg.ID || run.State != domain.RunSucceeded || run.AcceptedAt == nil ||
		route == nil || route.Status != domain.MessageRouteResolved || route.QueueState != "settled" ||
		len(route.DeliveryOutcomes) != 1 || route.DeliveryOutcomes[0].DeliveryID != run.DeliveryID {
		t.Fatalf("原消息未关联唯一已接收的运行：%+v", route)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		d, err := r.Delivery(f.scope, run.DeliveryID)
		if err != nil {
			return err
		}
		if d.State != domain.DeliveryAccepted || d.RecipientMemberID != member.ID || d.MessageID != msg.ID {
			t.Errorf("重放投递记录与原消息不符：%+v", d)
		}
		usage, err := r.RootBudgetUsage(f.scope, msg.ID, "", "", time.Now().UTC())
		if err != nil {
			return err
		}
		if usage.Turns != 1 || usage.FinishedTurns != 1 || usage.DirectedWakeups != 0 {
			t.Errorf("原消息下应只结算一次普通用户投递：%+v", usage)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
