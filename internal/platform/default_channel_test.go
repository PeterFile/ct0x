package platform_test

import (
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestProjectCreatesOneDefaultChannelOnRetry(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	input := domain.ProjectInput{Name: "本机项目", RootPath: t.TempDir(), CreateDefaultChannel: true}
	change := key("project with default channel")
	project, err := f.s.CreateProject(f.ctx, input, change)
	if err != nil || project.DefaultChannelID == "" {
		t.Fatalf("create project: %+v %v", project, err)
	}
	retried, err := f.s.CreateProject(f.ctx, input, change)
	if err != nil || retried.ID != project.ID || retried.DefaultChannelID != project.DefaultChannelID {
		t.Fatalf("retry create project: %+v %v", retried, err)
	}
	channels, err := f.s.Channels(f.ctx, project.ID, domain.PageQuery{})
	if err != nil || len(channels.Items) != 1 || channels.Items[0].ID != project.DefaultChannelID || channels.Items[0].Name != "日常" {
		t.Fatalf("default channel: %+v %v", channels, err)
	}

	for _, scope := range []domain.Scope{{ProjectID: project.ID, ChannelID: project.DefaultChannelID}, f.fixtureChannel(t, "独立频道", "new")} {
		channel, err := f.s.Channel(f.ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		members, err := f.s.Members(f.ctx, scope, domain.PageQuery{})
		if err != nil || len(members.Items) != 1 || members.Items[0].ID != channel.DefaultChatMemberID || members.Items[0].ProviderID != "test" || members.Items[0].CreatorID != domain.Platform {
			t.Fatalf("管理员 %+v %v", members, err)
		}
		history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{})
		if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != channel.DefaultChatMemberID || history.Items[0].Content != "已创建管理员 Bot「频道管理员」，已加入频道" {
			t.Fatalf("创建通知 %+v %v", history, err)
		}
	}
}

func TestChannelBotManagesTeam(t *testing.T) {
	f := newFixture(t)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.scope = f.fixtureChannel(t, "协作", "bot")
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 1 {
		t.Fatalf("成员 %+v %v", members, err)
	}
	admin := members.Items[0]
	f.message(t, domain.MessageInput{Content: "创建一位前端成员"}, key("recruit"))
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
	defer close(run.finish)
	tools, err := f.s.ListMemberTools(f.ctx, run.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []domain.ToolName{domain.ToolCreateMember, domain.ToolCreateTask, domain.ToolCoordinateTask, domain.ToolChannelTodos, domain.ToolReadTaskProgress} {
		if !slices.Contains(tools, tool) {
			t.Fatalf("管理员缺少 %s", tool)
		}
	}
	in := domain.ToolCreateMemberInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "frontend"}, Role: "前端开发"}
	out, err := f.s.CallMemberTool(f.ctx, run.id, domain.MemberCall{Name: domain.ToolCreateMember, Input: in, PayloadSHA256: key("frontend").PayloadSHA256})
	if err != nil || out.(domain.Member).CreatorID != admin.ID {
		t.Fatalf("管理员增员失败 %v", err)
	}
}
