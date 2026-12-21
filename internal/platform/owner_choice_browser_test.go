package platform_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestOwnerChoiceBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_OWNER_CHOICE_E2E") != "1" {
		t.Skip("设置 AW_RUN_OWNER_CHOICE_E2E=1 运行负责人选择检查")
	}
	f := newFixtureWithRouter(t, testMessageRouter(func(ctx context.Context, _ routeproposal.Request) (routeproposal.Proposal, error) {
		spec := ctx.Value(fixtureRouteKey{}).(fixtureRouteSpec)
		return routeproposal.Proposal{Intent: spec.Intent, GoalSummary: spec.Goal}, nil
	}), "")
	f.member(t, "小林", domain.Permanent)
	selected := f.member(t, "小周", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{
		Enabled: true, AllowPreparation: true, DiscussionBudget: 4,
	}, key("owner policy")); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"周报", "月报"} {
		out := f.routedMessage(t, domain.MessageInput{Content: "请核实" + subject + "中引用的数字。"}, key(subject),
			fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "核对" + subject})
		if out.Task != nil || out.Decision == nil || out.Decision.Question.Action != domain.ChooseOwner ||
			len(out.Decision.Question.Options) != 3 {
			t.Fatalf("应先生成负责人选择而不分派任务，实际为 %+v", out.Decision)
		}
	}
	runChatBrowser(t, f.s, os.Getenv("AW_OWNER_CHOICE_EVIDENCE"), "owner-choice")
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("两次选择都应取得回执 %+v %v", pending, err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("只有选中成员后提交才分派任务 %+v %v", tasks, err)
	}
	task := tasks.Items[0]
	if task.AssigneeMemberID != selected.ID || !strings.Contains(task.Description, "引用的数字") ||
		(task.Title != "核对月报" && task.Title != "核对周报") {
		t.Fatalf("任务目标、原话或负责人不符 %+v", task)
	}
}
