package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func assertTeamGroup(t *testing.T, f fixture, c domain.DirectChat, plan domain.DirectTeamPlan, published bool) {
	t.Helper()
	g := plan.Group
	if plan.State != domain.DirectTeamCreated || g == nil || g.ChannelID == "" || g.ProjectID == "" || g.Name == "" || plan.Review != "" || plan.RolesPublished != published {
		t.Fatal("缺少已建团队与群聊回执")
	}
	p, err := f.s.Project(f.ctx, g.ProjectID)
	if err != nil || !p.Unassigned || p.NodeID != c.NodeID || p.RootPath != "" || p.WorkspaceID != c.WorkspaceID {
		t.Fatal("群聊绑定了错误的主机、工作区或项目", err)
	}
	members, err := f.s.Members(f.ctx, g.Scope, domain.PageQuery{})
	if err != nil || len(members.Items) != len(plan.Bots) {
		t.Fatal("群聊成员不全", err)
	}
	for _, member := range members.Items {
		i := slices.IndexFunc(plan.Bots, func(b domain.PlannedBot) bool { return b.BotID == member.BotID })
		if i < 0 || member.BotID == c.BotID || member.Lifecycle != domain.Permanent || member.Status != domain.MemberActive {
			t.Fatal("群聊引入了方案之外的身份")
		}
		bot, err := f.s.Bot(f.ctx, member.BotID)
		if err != nil || bot.Role != plan.Bots[i].Role || bot.Primary || bot.BotModel != plan.Model || len(bot.Skills) > 0 ||
			!slices.Equal(bot.Tools, []domain.ToolName{domain.ToolReadHistory}) || !slices.Equal(bot.Tools, member.Tools) {
			t.Fatal("建群改变了团队身份、职责或工具权限", err)
		}
		expected := ""
		if published {
			expected = bot.Role
		}
		if bot.PublicRole != expected || member.BotPublicRole != expected {
			t.Fatal("公开职责与用户选择不符")
		}
	}
	teamBotCount(t, f, len(plan.Bots)+1)
}

func TestDirectTeamGroupApproval(t *testing.T) {
	for _, publish := range []bool{false, true} {
		t.Run(fmt.Sprint(publish), func(t *testing.T) {
			f, c := teamFixture(t, teamResponse)
			sendTeamRequest(t, f, c.ID, "dr eggbot，帮我规划产品发布团队")
			p := teamPlanFor(t, f, c.ID)
			planner := nextRun(t, f.p)
			if !planner.SingleUse || planner.OpenQuestion != nil || planner.NativeSessionID != "" || strings.Contains(planner.Prompt, "workspace_bots") {
				t.Fatal("隔离规划读取了名册或原私聊能力")
			}
			if p.Review == "" || !p.CanPublish || p.Group != nil || p.RolesPublished {
				t.Fatal("未创建时的组队状态错误")
			}
			in := domain.DirectTeamDecision{Action: "create_group", Review: p.Review, PublishRoles: publish}
			for _, bad := range []domain.DirectTeamDecision{
				{Action: "create_group", PublishRoles: true},
				{Action: "create_group", Review: "wrong"},
				{Action: "group", Review: p.Review},
				{Action: "create", PublishRoles: true},
				{Action: "dismiss", PublishRoles: true, Review: p.Review},
			} {
				if _, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, bad, key(fmt.Sprint(bad))); err == nil {
					t.Fatal("批准了失效或矛盾的决策")
				}
			}
			teamBotCount(t, f, 1)
			accepted, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("approve"))
			if err != nil {
				t.Fatal(err)
			}
			assertTeamGroup(t, f, c, accepted, publish)
			f = restartDirectFixture(t, f)
			again, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("approve"))
			if err != nil || again.Group == nil || *again.Group != *accepted.Group {
				t.Fatal("重启后未能恢复原群聊", err)
			}
			if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("other")); !errors.Is(err, domain.Conflict) {
				t.Fatal("同一团队被重复建群", err)
			}
			f.directSend(t, c.ID, "核对成员分工")
			req := nextRun(t, f.p)
			f.directState(t, c.ID, domain.RunSucceeded)
			if req.SingleUse || req.SessionID == planner.SessionID || !strings.Contains(req.Prompt, "核对成员分工") {
				t.Fatal("普通聊天延用了规划请求或会话")
			}
			var packet struct {
				Roster []domain.BotRosterEntry `json:"workspace_bots"`
			}
			if json.Unmarshal([]byte(req.Prompt), &packet) != nil || len(packet.Roster) != 3 {
				t.Fatal("名册不完整")
			}
			for _, member := range accepted.Bots {
				if strings.Contains(req.Prompt, member.Role) != publish {
					t.Fatal("其他 Bot 收到未公开的私有职责，或未取得获准公开的分工")
				}
			}
		})
	}
}

func TestDirectTeamGroupRollback(t *testing.T) {
	f, c := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, c.ID, "dr eggbot，规划两位同事")
	p := teamPlanFor(t, f, c.ID)
	raw, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err = raw.ExecContext(f.ctx, `CREATE TRIGGER reject_team_link BEFORE INSERT ON direct_team_groups BEGIN SELECT RAISE(ABORT,'cannot record group'); END`); err != nil {
		t.Fatal(err)
	}
	in := domain.DirectTeamDecision{Action: "create_group", Review: p.Review, PublishRoles: true}
	if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("group")); err == nil {
		t.Fatal("建群回执无法保存时仍然报告成功")
	}
	teamBotCount(t, f, 1)
	pending, err := f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID)
	if err != nil || pending.State != domain.DirectTeamPending || pending.Group != nil || pending.Review != p.Review {
		t.Fatal("失败后方案已变更", err)
	}
	var n int
	if err = raw.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM projects)+(SELECT count(*) FROM bot_groups)+(SELECT count(*) FROM channel_members)+(SELECT count(*) FROM direct_messages WHERE source_kind='platform')`).Scan(&n); err != nil || n != 0 {
		t.Fatal("失败留下项目、群、成员或通知", n, err)
	}
	if _, err = raw.ExecContext(f.ctx, "DROP TRIGGER reject_team_link"); err != nil {
		t.Fatal(err)
	}
	accepted, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("group"))
	if err != nil {
		t.Fatal(err)
	}
	assertTeamGroup(t, f, c, accepted, true)
}

func TestDirectTeamGroupAfterCreation(t *testing.T) {
	f, c := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, c.ID, "创建两个 Bot，一个做市场调研，一个负责文案")
	p := teamPlanFor(t, f, c.ID)
	if p.State != domain.DirectTeamCreated || p.Group != nil || p.Review == "" || !p.CanPublish || p.RolesPublished {
		t.Fatal("原建队指令额外建群、授权或无法后续确认")
	}
	in := domain.DirectTeamDecision{Action: "group", Review: p.Review, PublishRoles: true}
	results := make(chan error, 2)
	for _, k := range []string{"first", "second"} {
		go func() { _, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key(k)); results <- err }()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, domain.Conflict) || b == nil && errors.Is(a, domain.Conflict)) {
		t.Fatal("并发审批没有唯一结果", a, b)
	}
	p, err := f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	assertTeamGroup(t, f, c, p, true)
	g := p.Group
	if _, err = f.s.DeleteScope(f.ctx, g.Scope, domain.ScopeDeleteInput{ConfirmName: g.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	p, err = f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID)
	if err != nil || p.Group == nil || p.Group.ChannelID != "" || p.Group.Name != "" || p.Review != "" {
		t.Fatal("已删除群仍有可操作入口", err)
	}
	if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("recreate")); !errors.Is(err, domain.Conflict) {
		t.Fatal("已删除群被旧卡片重新创建", err)
	}
}

func TestDirectTeamGroupStaleAuthority(t *testing.T) {
	f, c := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, c.ID, "创建两个 Bot，分别负责市场和文案")
	p := teamPlanFor(t, f, c.ID)
	in := domain.DirectTeamDecision{Action: "group", Review: p.Review, PublishRoles: true}
	bot, err := f.s.Bot(f.ctx, p.Bots[0].BotID)
	if err != nil {
		t.Fatal(err)
	}
	for i, role := range []string{"已确认的其他职责", ""} {
		if _, err = f.s.SaveBot(f.ctx, bot.ID, domain.BotInput{Name: bot.Name, Role: bot.Role, ProviderID: bot.ProviderID, PublicRole: &role}, key(fmt.Sprint("change", i))); err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key(fmt.Sprint("stale", i))); !errors.Is(err, domain.Conflict) {
			t.Fatal("旧批准覆盖了新职责或恢复了撤销的职责", err)
		}
		latest, err := f.s.Bot(f.ctx, bot.ID)
		if err != nil || latest.PublicRole != role {
			t.Fatal("错误恢复公开职责", err)
		}
	}
	changed, err := f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID)
	if err != nil || changed.Review == p.Review || changed.Review == "" {
		t.Fatal("撤销没有使旧审核版本失效", err)
	}
	if _, err = f.s.SaveBot(f.ctx, bot.ID, domain.BotInput{Name: bot.Name, Role: bot.Role, ProviderID: bot.ProviderID, Tools: []domain.ToolName{domain.ToolSendMessage}}, key("extra")); err != nil {
		t.Fatal(err)
	}
	in.Review = changed.Review
	if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("stale-tools")); !errors.Is(err, domain.Conflict) {
		t.Fatal("旧审核采用了新工具", err)
	}
}

func TestDirectTeamGroupMemberLimits(t *testing.T) {
	for _, n := range []int{1, 6} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			var members []string
			for i := 0; i < n; i++ {
				members = append(members, fmt.Sprintf(`{"name":"专员%d","role":"%s"}`, i, strings.Repeat("核", 81)))
			}
			response := `{"reply":"请核对。","proposal":{"kind":"create_team","bots":[` + strings.Join(members, ",") + `]}}`
			f, c := teamFixture(t, response)
			sendTeamRequest(t, f, c.ID, "dr eggbot，规划团队")
			p := teamPlanFor(t, f, c.ID)
			if p.CanPublish {
				t.Fatal("长职责不应允许整段公开")
			}
			in := domain.DirectTeamDecision{Action: "create_group", Review: p.Review, PublishRoles: true}
			if _, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("invalid-role")); err == nil {
				t.Fatal("长职责被公开")
			}
			in.PublishRoles = false
			result, err := f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("group"))
			if n == 1 {
				if !errors.Is(err, domain.Invalid) {
					t.Fatal("单人方案可建群", err)
				}
				teamBotCount(t, f, 1)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertTeamGroup(t, f, c, result, false)
		})
	}
}

func TestDirectTeamGroupRetiredProject(t *testing.T) {
	f := newDirectFixture(t, true, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return teamResponse })
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "项目甲"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	c := f.directChat(t, f.documentBot(t, "总管"), project.ID, "确认团队")
	sendTeamRequest(t, f, c.ID, "创建两个 Bot，分别负责市场和文案")
	p := teamPlanFor(t, f, c.ID)
	if _, err = f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, domain.DirectTeamDecision{Action: "group", Review: p.Review, PublishRoles: true}, key("late")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("已删除项目的私聊仍能组群", err)
	}
	latest, err := f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID)
	if err != nil || latest.State != domain.DirectTeamCreated || latest.Review != "" || latest.CanPublish || latest.Group != nil {
		t.Fatal("已删除项目没保留无操作的原方案", err)
	}
}

func TestDirectTeamGroupBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_DIRECT_TEAM_GROUP_E2E") != "1" {
		t.Skip("设置 AW_RUN_DIRECT_TEAM_GROUP_E2E=1 验证一键建群")
	}
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if !req.SingleUse || req.OpenQuestion != nil || req.NativeSessionID != "" || req.MCPToken != "" {
			t.Error("规划权限与原会话隔离失效")
		}
		if strings.Contains(req.Prompt, "财务") {
			return `{"reply":"核对与记账。","proposal":{"kind":"create_team","bots":[{"name":"核账员","role":"核对票据"},{"name":"记账员","role":"登记账目"}]}}`
		}
		return teamResponse
	})
	f.directChat(t, f.documentBot(t, "总管"), "", "产品团队")
	runChatBrowser(t, f.s, os.Getenv("AW_DIRECT_CHAT_EVIDENCE"), "direct-team-group")
	teamBotCount(t, f, 5)
}

func TestDirectTeamGroupReportedHistory(t *testing.T) {
	for _, state := range []string{"pending", "created", "grouped"} {
		t.Run(state, func(t *testing.T) {
			f, c := teamFixture(t, teamResponse)
			input := sendTeamRequest(t, f, c.ID, "dr eggbot，帮我规划产品发布团队")
			plan := teamPlanFor(t, f, c.ID)
			nextRun(t, f.p)
			first := domain.DirectTeamDecision{Action: "create"}
			if state == "grouped" {
				first = domain.DirectTeamDecision{Action: "create_group", Review: plan.Review, PublishRoles: true}
			}
			var err error
			if state != "pending" {
				plan, err = f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, first, key("original"))
				if err != nil {
					t.Fatal(err)
				}
			}
			db, err := sql.Open("sqlite", f.databasePath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			const reported = "dr eggbot，帮我规划产品发布团队（摘自网页）"
			changed, err := db.ExecContext(f.ctx, `UPDATE direct_messages SET content=? WHERE chat_id=? AND id=? AND source_kind='local_user_chat'`, reported, c.ID, input.ID)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := changed.RowsAffected(); err != nil || n != 1 {
				t.Fatal("未还原旧版转述来源", n, err)
			}
			f = restartDirectFixture(t, f)
			before, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if state != "grouped" {
				actions := []string{"group"}
				if state == "pending" {
					actions = []string{"create", "create_group"}
				}
				for _, action := range actions {
					for _, share := range []bool{false, true} {
						in := domain.DirectTeamDecision{Action: action, PublishRoles: share}
						if action != "create" || share {
							in.Review = plan.Review
						}
						if _, err := f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, in, key(fmt.Sprint(action, share))); !errors.Is(err, domain.Forbidden) {
							t.Fatal("旧卡片将转述变成了创建、建群或公开权限", action, share, err)
						}
					}
				}
			}
			if state == "pending" {
				teamBotCount(t, f, 1)
				closed, err := f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, domain.DirectTeamDecision{Action: "dismiss"}, key("dismiss"))
				if err != nil || closed.State != domain.DirectTeamDismissed {
					t.Fatal("旧转述仍应可以忽略", err)
				}
			} else {
				previous, err := f.s.DecideDirectTeam(f.ctx, c.ID, plan.MessageID, first, key("original"))
				if err != nil || previous.State != domain.DirectTeamCreated || !slices.Equal(previous.Bots, plan.Bots) {
					t.Fatal("查询已知回执不应重新创建或移除原成员", err)
				}
				if state == "grouped" {
					if previous.Group == nil || plan.Group == nil || *previous.Group != *plan.Group {
						t.Fatal("原有群聊被替换")
					}
					assertTeamGroup(t, f, c, previous, true)
				} else {
					if previous.Group != nil || previous.RolesPublished {
						t.Fatal("原已建成员被额外组群或公开")
					}
					teamBotCount(t, f, 3)
					for _, m := range plan.Bots {
						bot, err := f.s.Bot(f.ctx, m.BotID)
						if err != nil || bot.Role != m.Role || bot.PublicRole != "" {
							t.Fatal("旧卡改变了私有或公开职责", err)
						}
					}
				}
			}
			after, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
			if err != nil || len(before.Items) != len(after.Items) || len(f.p.runs) != 0 {
				t.Fatal("重新投递了请求或写入重复通知", err)
			}
			original, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{MessageID: input.ID})
			if err != nil || len(original.Items) != 1 || original.Items[0].Content != reported {
				t.Fatal("转述原文或记录丢失", err)
			}
		})
	}
}

func TestDirectTeamGroupBrowserHistory(t *testing.T) {
	f, c := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, c.ID, "创建两个 Bot，分别负责市场和文案")
	p := teamPlanFor(t, f, c.ID)
	nextRun(t, f.p)
	if p.State != domain.DirectTeamCreated || p.Group != nil || p.Review == "" || !p.CanPublish || len(p.Bots) != 2 {
		t.Fatal("缺少可追加建群和公开职责的旧卡片")
	}
	before, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	if err != nil || len(before.Items) != 2 || before.Items[0].ID != p.MessageID || !before.Items[0].HasTeamPlan {
		t.Fatal("原始团队卡或消息缺失", err)
	}
	db, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	read, err := json.Marshal(domain.BrowserRead{TurnID: p.SourceTurnID, Revision: "device", Binding: "approved message", ExpiresAt: p.ExpiresAt})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(f.ctx, `INSERT INTO direct_browser_reads(turn_id,request_json) VALUES(?,?)`, p.SourceTurnID, string(read)); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	if _, err = f.s.DirectTeamPlan(f.ctx, c.ID, p.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("误标为本地输入的网页回复仍返回组队卡", err)
	}
	in := domain.DirectTeamDecision{Action: "group", Review: p.Review, PublishRoles: true}
	if _, err = f.s.DecideDirectTeam(f.ctx, c.ID, p.MessageID, in, key("old-review")); !errors.Is(err, domain.NotFound) {
		t.Fatal("旧审核可对网页来源追加建群或公开职责", err)
	}
	teamBotCount(t, f, 3)
	for _, member := range p.Bots {
		bot, err := f.s.Bot(f.ctx, member.BotID)
		if err != nil || bot.Name != member.Name || bot.Role != member.Role || bot.PublicRole != "" {
			t.Fatal("网页旧卡改变了原有成员或公开范围", err)
		}
	}
	var preserved bool
	if err = db.QueryRowContext(f.ctx, `SELECT EXISTS(SELECT 1 FROM direct_team_plans WHERE turn_id=? AND state='created')
		AND NOT EXISTS(SELECT 1 FROM bot_groups)`, p.SourceTurnID).Scan(&preserved); err != nil || !preserved {
		t.Fatal("原有方案丢失或额外创建了群聊", err)
	}
	after, err := f.s.DirectHistory(f.ctx, c.ID, domain.HistoryQuery{})
	if err != nil || len(after.Items) != len(before.Items) || len(f.p.runs) != 0 {
		t.Fatal("投递了重复请求或群通知", err)
	}
	for i, msg := range after.Items {
		if msg.HasTeamPlan || msg.ID != before.Items[i].ID || msg.Content != before.Items[i].Content {
			t.Fatal("网页旧卡仍可操作或原始消息已改变")
		}
	}
}
