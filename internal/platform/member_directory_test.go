package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestMemberRejectsWorkspaceSetting(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "林青", domain.Permanent)
	server := sliceRoutes(t, f)
	path := channelAPI(f.scope) + "/members"
	input := map[string]string{"name": "修改后的名称", "provider_id": "test", "workspace": "/retired-member-directory"}
	t.Run("create", func(t *testing.T) {
		sliceRequest(t, server, "POST", path, input, "create with workspace", 400, nil)
	})
	t.Run("edit", func(t *testing.T) {
		sliceRequest(t, server, "PATCH", path+"/"+string(member.ID), input, "edit with workspace", 400, nil)
	})
	var roster domain.Page[domain.Member]
	body := sliceRequest(t, server, "GET", path, nil, "", 200, &roster)
	if len(roster.Items) != 1 || roster.Items[0].Name != member.Name || strings.Contains(body, `"workspace"`) {
		t.Fatal("失效的工作目录设置改变了成员资料")
	}
}

func TestChannelDirectoryKeepsFormerIdentitiesOutOfActiveRoster(t *testing.T) {
	f := newFixture(t)
	former := f.member(t, "蓝鲸", domain.Temporary)
	active := f.member(t, "阿澈", domain.Permanent)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, former.ID, key("directory exit")); err != nil {
		t.Fatal(err)
	}
	server := sliceRoutes(t, f)
	path := channelAPI(f.scope) + "/members"
	var roster domain.Page[domain.Member]
	sliceRequest(t, server, "GET", path, nil, "", 200, &roster)
	if len(roster.Items) != 1 || roster.Items[0].ID != active.ID {
		t.Fatal("the default roster must only include active members")
	}
	got := make(map[domain.ID]domain.Member)
	for cursor := ""; ; {
		var page domain.Page[domain.Member]
		body := sliceRequest(t, server, "GET", path+"?include_left=true&limit=1"+cursor, nil, "", 200, &page)
		if strings.Contains(body, `"workspace"`) {
			t.Fatal("成员名单仍返回已停用的工作目录")
		}
		if len(page.Items) != 1 || got[page.Items[0].ID].ID != "" {
			t.Fatalf("expected a different member on each page, got %d", len(page.Items))
		}
		got[page.Items[0].ID] = page.Items[0]
		if page.NextCursor == "" {
			break
		}
		cursor = "&before=" + page.NextCursor
	}
	left := got[former.ID]
	if len(got) != 2 || got[active.ID].Status != domain.MemberActive || left.Status != domain.MemberLeft ||
		left.Name != former.Name || left.Role != former.Role || left.Lifecycle != domain.Temporary || !left.CreatedAt.Equal(former.CreatedAt) {
		t.Fatal("the directory must preserve the historical sender identity")
	}
	if left.ProviderID != "" || left.Model != "" || left.OwnerID != "" || len(left.Tools)+len(left.Skills) != 0 {
		t.Fatal("the directory must not expose former members' configuration")
	}
	other := f.fixtureChannel(t, "隔离频道", "other directory")
	var empty domain.Page[domain.Member]
	sliceRequest(t, server, "GET", channelAPI(other)+"/members?include_left=true", nil, "", 200, &empty)
	if len(empty.Items) != 0 {
		t.Fatal("a channel must not include another channel's members")
	}
	sliceRequest(t, server, "GET", path+"?include_left=unknown", nil, "", 400, nil)
}
