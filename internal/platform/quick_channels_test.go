package platform_test

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

func TestQuickChannelNamesAndMembers(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "海星", Role: "整理", ProviderID: "test"}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	api := libraryAPI(t, f)
	const path = "/api/v1/quick-channels"
	if res := libraryRequest(t, api, http.MethodPost, path, "denied", "member", domain.QuickChannelInput{}); res.Code != http.StatusForbidden {
		t.Fatalf("不应允许成员访问 %d", res.Code)
	}
	create := func(k string) domain.Channel {
		t.Helper()
		response := libraryRequest(t, api, http.MethodPost, path, k, "", map[string]any{"project_id": f.scope.ProjectID, "bot_ids": []domain.ID{bot.ID}})
		c := libraryResponse[domain.Channel](t, response, http.StatusCreated)
		if response.Header().Get("Cache-Control") != "no-store" || c.ID == "" || c.ProjectID != f.scope.ProjectID || c.Name != "新频道" || c.DefaultChatMemberID == "" {
			t.Fatalf("创建失败 %d %s", response.Code, response.Body)
		}
		return c
	}
	first := create("one")
	if replay := create("one"); replay.ID != first.ID {
		t.Fatalf("重试新建了另一个频道 %+v", replay)
	}
	archived := true
	if _, err := f.s.UpdateChannel(f.ctx, domain.Scope{ProjectID: first.ProjectID, ChannelID: first.ID}, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	second := create("two")
	if second.ID == first.ID || second.LookupName != "新频道 2" {
		t.Fatalf("重复新建失败 %+v", second)
	}
	scope := domain.Scope{ProjectID: second.ProjectID, ChannelID: second.ID}
	members, err := f.s.Members(f.ctx, scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 2 {
		t.Fatalf("初始成员 %+v %v", members, err)
	}
	var joined domain.ID
	for _, member := range members.Items {
		if member.BotID == bot.ID && member.Name == bot.Name && member.CreatorID == domain.LocalUser {
			joined = member.ID
		}
	}
	if joined == "" {
		t.Fatal("未加入指定 Bot")
	}
	desc := "整理文件"
	if c, err := f.s.UpdateChannel(f.ctx, scope, domain.ScopeUpdate{Description: &desc, DefaultChatMemberID: &joined}, key("member")); err != nil || c.Name != "新频道" || c.DefaultChatMemberID != joined {
		t.Fatalf("保存管理员时误改名 %+v %v", c, err)
	}
	for name, id := range map[string]domain.ID{"群": f.scope.ChannelID, "新频道": first.ID, "新频道 2": second.ID} {
		c, err := f.s.ChannelByName(f.ctx, scope.ProjectID, name)
		if err != nil || c.ID != id {
			t.Fatalf("名称 %q 查询错误 %+v %v", name, c, err)
		}
	}
	seen := map[domain.ID]string{}
	for q := (domain.PageQuery{Limit: 1}); ; {
		page, err := f.s.Channels(f.ctx, scope.ProjectID, q)
		if err != nil || len(page.Items) != 1 || seen[page.Items[0].ID] != "" {
			t.Fatalf("翻页重复或缺失 %+v %v", page, err)
		}
		seen[page.Items[0].ID] = page.Items[0].Name
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	if len(seen) != 3 || seen[first.ID] != "新频道" || seen[second.ID] != "新频道" {
		t.Fatalf("列表显示名错误 %+v", seen)
	}
	list, err := f.s.Conversations(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[domain.ID]string)
	for _, item := range list.Items {
		if c := item.Channel; c != nil {
			names[c.ID] = c.Name
		}
	}
	if names[first.ID] != "新频道" || names[second.ID] != "新频道" {
		t.Fatalf("统一会话列表未保留同名频道的显示名 %+v", names)
	}
	title := "日报"
	if c, err := f.s.UpdateChannel(f.ctx, scope, domain.ScopeUpdate{Name: &title}, key("rename")); err != nil || c.Name != title || c.LookupName != "" {
		t.Fatalf("手动改名失败 %+v %v", c, err)
	}
	if c, err := f.s.ChannelByName(f.ctx, scope.ProjectID, title); err != nil || c.ID != second.ID || c.Name != title {
		t.Fatalf("手动改名未生效 %+v %v", c, err)
	}
}

func TestQuickChannelProjectsAndRollback(t *testing.T) {
	f := newFixture(t)
	create := func(input domain.QuickChannelInput, k string) domain.Channel {
		t.Helper()
		c, err := f.s.CreateQuickChannel(f.ctx, input, key(k))
		if err != nil || c.Name != "新频道" || c.ID == "" || c.ProjectID == "" {
			t.Fatalf("快捷新建失败 %+v %v", c, err)
		}
		return c
	}
	blank := create(domain.QuickChannelInput{}, "blank")
	other := create(domain.QuickChannelInput{}, "other")
	if blank.ProjectID == other.ProjectID || create(domain.QuickChannelInput{}, "blank").ID != blank.ID {
		t.Fatal("空白会话共用操作目录或重复创建")
	}
	p, err := f.s.Project(f.ctx, blank.ProjectID)
	if err != nil || !p.Unassigned || p.RootPath != "" || p.Name != "未归属项目" {
		t.Fatalf("空白项目 %+v %v", p, err)
	}
	folder := t.TempDir()
	in := domain.QuickChannelInput{RootPath: folder}
	local := create(in, "folder")
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	p, err = f.s.Project(f.ctx, local.ProjectID)
	if err != nil || p.Unassigned || p.RootPath != root || p.Name != filepath.Base(root) || create(in, "folder").ID != local.ID {
		t.Fatalf("本地文件夹项目 %+v %v", p, err)
	}
	for k, input := range map[string]domain.QuickChannelInput{
		"both":                {ProjectID: f.scope.ProjectID, RootPath: folder},
		"reuse":               {ProjectID: blank.ProjectID},
		"bad-root":            {RootPath: f.serviceConfig.DataDir},
		"bad-member":          {RootPath: folder, BotIDs: []domain.ID{"missing"}},
		"bad-member-existing": {ProjectID: f.scope.ProjectID, BotIDs: []domain.ID{"missing"}},
	} {
		if _, err := f.s.CreateQuickChannel(f.ctx, input, key(k)); err == nil {
			t.Fatalf("不应允许 %s", k)
		}
	}
	projects, err := f.s.Projects(f.ctx, domain.PageQuery{})
	if err != nil || len(projects.Items) != 4 {
		t.Fatalf("失败后遗留项目 %+v %v", projects, err)
	}
	channels, err := f.s.Channels(f.ctx, f.scope.ProjectID, domain.PageQuery{})
	if err != nil || len(channels.Items) != 1 {
		t.Fatalf("失败后遗留频道 %+v %v", channels, err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: other.ProjectID, ChannelID: other.ID}, domain.ScopeDeleteInput{ConfirmName: other.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{}, key("other")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("已删除会话仍可重放 %v", err)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, local.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{ProjectID: local.ProjectID}, key("archived")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("未阻止归档项目写入 %v", err)
	}
}

func TestQuickChannelKeepsBlankProjectIsolated(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "编辑")
	c, err := f.s.CreateQuickChannel(f.ctx, domain.QuickChannelInput{}, key("blank"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateChannel(f.ctx, c.ProjectID, domain.ChannelInput{Name: "误用"}, key("bind-channel")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("空白会话项目不应创建另一频道 %v", err)
	}
	if _, err := f.s.CreateDirectChat(f.ctx, domain.DirectChatInput{BotID: bot, ProjectID: c.ProjectID}, key("bind-direct")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("空白会话项目不应绑定普通私聊 %v", err)
	}
	for _, kind := range []string{"new_channel", "new_direct_chat"} {
		input := domain.ScheduleInput{Title: "值班", Rule: domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60}, Target: domain.ScheduleTarget{Kind: kind, ProjectID: c.ProjectID, BotID: bot, Content: "整理提纲"}}
		if _, err := f.s.CreateSchedule(f.ctx, input, key(kind)); !errors.Is(err, domain.Invalid) {
			t.Fatalf("不应定时创建 %s %v", kind, err)
		}
	}
	scope := domain.Scope{ProjectID: c.ProjectID, ChannelID: c.ID}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		_, err := tx.InsertMessage(domain.Message{Scope: scope, ID: "origin", SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "整理提纲", CreatedAt: c.CreatedAt})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	branch := createChatBranch(t, f, bot, domain.BranchSource{ProjectID: c.ProjectID, ChannelID: c.ID, MessageID: "origin"}, "提纲分支")
	if branch.ProjectID != c.ProjectID {
		t.Fatal("源内分支丢失所属项目")
	}
}
