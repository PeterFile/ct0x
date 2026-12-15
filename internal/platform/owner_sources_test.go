package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestOwnerReceivesOnlyLinkedSources(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "归档任务负责人", domain.Permanent)
	goal := f.message(t, domain.MessageInput{Content: "目标：归档北区样本，保留登记日期", RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("objective")).Message
	admitted := f.routedMessage(t, domain.MessageInput{Content: "开始整理归档样本", ReplyToMessageID: goal.ID}, key("start work"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal.Content, ObjectiveText: goal.Content, SpeakerNames: []string{owner.Name}})
	if admitted.Task == nil || admitted.Decision != nil {
		t.Fatal("没有按用户原话创建子区")
	}
	task := admitted.Task
	add := func(text string, mode domain.WorkConstraintMode) domain.TaskWorkInput {
		t.Helper()
		input, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{Content: text, Constraint: text,
			ConstraintMode: mode}, key(text))
		if err != nil {
			t.Fatal(err)
		}
		return input
	}
	add("给北区样本标临时编号", domain.AppendWorkConstraint)
	recent := add("停用临时编号，保留登记日期", domain.ReplaceWorkConstraint)
	const noise = "南区样本的闲聊消息"
	f.message(t, domain.MessageInput{Content: noise, RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("unrelated message"))
	run := startOfflineTask(t, f, task.ID)
	if strings.Contains(run.request.Prompt, noise) || !strings.Contains(run.request.Prompt, recent.Content) {
		t.Fatalf("owner prompt does not reflect current constraints: %s", run.request.Prompt)
	}
	if !strings.Contains(run.request.Prompt, goal.Content) || !strings.Contains(run.request.Prompt, admitted.Message.Content) {
		t.Fatal("子区负责人没有收到用户原始目标和本轮要求")
	}
}
