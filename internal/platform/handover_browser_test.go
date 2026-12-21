package platform_test

import (
	"os"
	"testing"

	"agentworkspace/internal/domain"
)

func TestHandoverBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_HANDOVER_E2E") != "1" {
		t.Skip("设置 AW_RUN_HANDOVER_E2E=1 运行任务交接浏览器验证")
	}
	f := newFixture(t)
	owner := f.member(t, "小李", domain.Permanent)
	next := f.member(t, "小陈", domain.Permanent)
	leaving := f.member(t, "小周", domain.Temporary)
	replacement := f.member(t, "小吴", domain.Temporary)
	active := openSubarea(t, f, "导出字段", owner.ID)
	other := openSubarea(t, f, "核对图表", leaving.ID)
	original := f.routedMessage(t, domain.MessageInput{
		SubareaID: active.ID, Content: "@小陈 请接手修改导出字段", RecipientMemberIDs: []domain.ID{next.ID},
	}, key("handover"), fixtureRouteSpec{})
	if original.Decision == nil || original.Decision.OwnerMemberID != owner.ID {
		t.Fatal("没有取得在任交接事项")
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, leaving.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(pending.Items) != 2 {
		t.Fatalf("在任、离任交接应各有一项，取得 %d 项，错误 %v", len(pending.Items), err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_HANDOVER_EVIDENCE"), "handover")
	for id, member := range map[domain.ID]domain.ID{active.ID: next.ID, other.ID: replacement.ID} {
		task, err := f.s.Task(f.ctx, f.scope, id)
		if err != nil || task.AssigneeMemberID != member || task.Assignment == nil || task.Assignment.MemberID != member {
			t.Fatalf("交接后任务负责人或实际分派不符，错误 %v", err)
		}
	}
	if pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(pending.Items) != 0 {
		t.Fatalf("提交后仍有 %d 项待决，错误 %v", len(pending.Items), err)
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range members.Items {
		if member.ID == replacement.ID && member.Lifecycle == domain.Permanent && member.TaskID == "" {
			return
		}
	}
	t.Fatal("接手人未按明确选择转为固定成员")
}
