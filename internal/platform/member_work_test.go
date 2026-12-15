package platform_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberWorkReadsOnlyScopedRunsAssignmentsAndDelegations(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	const prior = "讨论导出时区"
	f.message(t, domain.MessageInput{Content: prior, RecipientMemberIDs: []domain.ID{f.owner.ID}}, key("earlier-discussion"))
	chat := f.next(t)
	close(chat.release)
	f.waitForSettled(t, chat.identity.TurnID)
	f.requestDelegation(t)
	child := f.next(t)
	defer close(child.release)

	path := func(id domain.ID) string {
		return fmt.Sprintf("/api/v1/projects/%s/channels/%s/members/%s/work", f.scope.ProjectID, f.scope.ChannelID, id)
	}
	read := func(id domain.ID, before string) domain.Page[domain.MemberWorkItem] {
		t.Helper()
		endpoint := path(id) + "?limit=1&before=" + url.QueryEscape(before)
		return response[domain.Page[domain.MemberWorkItem]](t, f.request("GET", endpoint, "", "", ""), 200)
	}
	for _, test := range []struct {
		run         taskRun
		kind, title string
	}{
		{owner, "task", f.task.Title},
		{child, "delegation", "请核查小样本"},
	} {
		member := test.run.identity.MemberID
		live := read(member, "")
		if len(live.Items) != 1 || live.Items[0].ID != test.run.identity.TurnID || live.Items[0].Section != "turns" ||
			live.Items[0].Kind != "turn" || live.Items[0].TaskID != f.task.ID || live.NextCursor == "" {
			t.Fatalf("成员运行未优先显示 %+v", live)
		}
		assigned := read(member, live.NextCursor)
		if len(assigned.Items) != 1 || assigned.Items[0].Kind != test.kind || assigned.Items[0].Title != test.title ||
			assigned.Items[0].TaskID != f.task.ID || assigned.Items[0].Section != "tasks" {
			t.Fatalf("成员工作不匹配 %+v", assigned)
		}
		if member == f.owner.ID {
			history := read(member, assigned.NextCursor)
			if assigned.NextCursor == "" || len(history.Items) != 1 || history.Items[0].Section != "history" ||
				history.Items[0].Title != prior || history.NextCursor != "" {
				t.Fatalf("缺少先前讨论 %+v", history)
			}
		} else if assigned.NextCursor != "" {
			t.Fatalf("受托成员收到了其他人的工作 %+v", assigned)
		}
	}
	if unrelated := read(f.coordinator.ID, ""); len(unrelated.Items) != 0 {
		t.Fatalf("无关成员收到工作 %+v", unrelated)
	}
	wrong := strings.Replace(path(f.owner.ID), "/channels/"+string(f.scope.ChannelID), "/channels/another", 1)
	if w := f.request("GET", wrong, "", "", ""); w.Code != 404 {
		t.Fatalf("跨频道查询返回 %d", w.Code)
	}
	if w := f.request("GET", path(f.child.ID)+"?before=bad", "", "", ""); w.Code != 400 {
		t.Fatalf("错误游标返回 %d", w.Code)
	}
}
