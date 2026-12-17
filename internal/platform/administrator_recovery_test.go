package platform_test

import (
	"context"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func TestAdministratorReturnsAfterProviderOutage(t *testing.T) {
	p := &statusTestProvider{testProvider: &testProvider{runs: make(chan domain.RunRequest, 10)}}
	f, _, _ := prepareProviderStatusFixture(t, p)
	status := installedProvider
	status.ID = "codex"
	status.MCPToolRoute = true
	p.selected.Store(status)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "王五", Role: "频道协作成员", Lifecycle: domain.Permanent, ProviderID: status.ID, Model: "gpt-6.1-terra"}, key("admin"))
	if err != nil {
		t.Fatal(err)
	}
	verify := func(want domain.ID) {
		t.Helper()
		c, err := f.s.Channel(f.ctx, f.scope)
		if err != nil || c.DefaultChatMemberID != want {
			t.Fatalf("默认接话人 %q，期望 %q，错误 %v", c.DefaultChatMemberID, want, err)
		}
	}
	verify(admin.ID)
	probe := func(install domain.InstallState) {
		t.Helper()
		status.Install = install
		p.selected.Store(status)
		if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	probe(domain.InstallMissing)
	for _, k := range []string{"offline", "still offline"} {
		sent := f.message(t, domain.MessageInput{Content: "创建一位前端成员"}, key(k))
		routeMessage(t, f, sent.Message.ID, domain.MessageRouteUnavailable)
		verify("")
	}
	probe(domain.InstallPresent)
	sent := f.message(t, domain.MessageInput{Content: "创建一位前端成员"}, key("online"))
	msg := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
	verify(admin.ID)
	run := takeBudgetedDiscussionRuns(t, ready, f.scope, admin)[admin.ID]
	defer close(run.finish)
	if msg.Route.Detail != "" || !strings.Contains(run.request.Prompt, `"create_member"`) {
		t.Fatal("恢复后未直接交给具备增员工具的管理员")
	}
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := collaborationFixture{fixture: f, server: server}
	turn := taskRun{request: run.request, identity: run.id}
	guide := toolResponse[struct{ Name, Description string }](t, api.tool(turn, domain.MemberMCPPath, "read_tool_guide", `{"name":"create_member"}`))
	if guide.Name != "create_member" || guide.Description == "" {
		t.Fatal("未能读取增员说明")
	}
	create := func() domain.Member {
		t.Helper()
		return toolResponse[domain.Member](t, api.tool(turn, domain.MemberMCPPath, guide.Name, `{"idempotency_key":"add-frontend","name":"前端成员","role":"前端开发"}`))
	}
	member := create()
	if member.ID == "" || member.CreatorID != admin.ID || member.Role != "前端开发" || member.ProviderID != admin.ProviderID || member.Model != admin.Model || create().ID != member.ID {
		t.Fatal("增员结果或幂等重试不正确")
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 2 {
		t.Fatalf("增员后名单异常 %v", err)
	}
	verify(admin.ID)
}

func TestFailedModelRouteRechecksAdministrator(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	f, _ := routedFixture(t, testMessageRouter(func(ctx context.Context, _ routeproposal.Request) (routeproposal.Proposal, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return routeproposal.Proposal{}, ctx.Err()
		case <-release:
			return routeproposal.Proposal{}, routeproposal.ErrInvalidProposal
		}
	}))
	admin := f.member(t, "王五", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	sent := f.message(t, domain.MessageInput{Content: "创建一位前端成员"}, key("pending"))
	waitFor(t, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	setChatDefault(t, f, admin.ID, "restore")
	close(release)
	msg := routeMessage(t, f, sent.Message.ID, domain.MessageRouteResolved)
	if msg.Route.Detail != "" || len(msg.Route.RecipientMemberIDs) != 1 || msg.Route.RecipientMemberIDs[0] != admin.ID {
		t.Fatalf("路由未使用已恢复的管理员 %+v", msg.Route)
	}
}
