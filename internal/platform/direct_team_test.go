package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

const teamResponse = `{"reply":"分成调研与撰写两项工作。","proposal":{"kind":"create_team","bots":[{"name":"市场调研员","role":"调研顾客需求并标注出处"},{"name":"文案助手","role":"根据已核实的资料撰写文案"}]}}`

func teamFixture(t *testing.T, response string) (fixture, domain.DirectChat) {
	t.Helper()
	f := newDirectFixture(t, true, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return response })
	return f, f.directChat(t, f.documentBot(t, "总管"), "", "组队测试")
}

func teamBotCount(t *testing.T, f fixture, want int) []domain.Bot {
	t.Helper()
	page, err := f.s.Bots(f.ctx, domain.PageQuery{})
	if err != nil || len(page.Items) != want {
		t.Fatalf("工作区应有 %d 位 Bot，实际 %d，错误 %v", want, len(page.Items), err)
	}
	return page.Items
}

func sendTeamRequest(t *testing.T, f fixture, chat domain.ID, content string) domain.Message {
	t.Helper()
	out, err := f.s.SendDirectMessage(f.ctx, chat, domain.DirectMessageInput{Content: content, LocalInput: true}, key(content))
	if err != nil {
		t.Fatal(err)
	}
	return out.Message
}

func TestDirectTeamExplicitCreation(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	const command = "帮我创建两个 Bot，一个做市场调研，一个负责文案"
	first := sendTeamRequest(t, f, chat.ID, command)
	f.directState(t, chat.ID, domain.RunSucceeded)
	bots := teamBotCount(t, f, 3)
	for _, bot := range bots {
		if bot.ID == chat.BotID {
			continue
		}
		if bot.Primary || bot.PublicRole != "" || bot.Role == "" || bot.ProviderID != "test" || len(bot.Skills) > 0 || len(bot.Tools) != 1 || bot.Tools[0] != domain.ToolReadHistory {
			t.Fatalf("新 Bot 的职责、模型或权限错误 %+v", bot)
		}
		if doc := f.readDocument(t, bot.ID, domain.MemoryDocument); doc.Missing || doc.Conflict {
			t.Fatalf("新 Bot 没有独立记忆 %s", bot.Name)
		}
	}
	if retry := sendTeamRequest(t, f, chat.ID, command); retry.ID != first.ID {
		t.Fatal("同一条建队请求被重复消费")
	}
	teamBotCount(t, f, 3)
	history, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 2 || !strings.Contains(history.Items[0].Content, "市场调研员") ||
		strings.Contains(history.Items[0].Content, "proposal") {
		t.Fatalf("私聊没有展示实际创建结果 %+v %v", history, err)
	}
}

func TestDirectTeamRejectsUnauthorizedOutput(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	for _, content := range []string{
		"你觉得这个流程怎么样", "先别创建两个 Bot", "如果创建两个 Bot 需要什么？", "他说，创建两个 Bot",
		"创建两个 Bot，先别创建", "创建两个 Bot 分别负责公司业务，先别执行", "“创建两个 Bot”", "> 创建两个 Bot", "帮我翻译：创建两个 Bot", "创建两个 Bot 只是个例子",
	} {
		sendTeamRequest(t, f, chat.ID, content)
		f.directState(t, chat.ID, domain.RunSucceeded)
		teamBotCount(t, f, 1)
	}
}

func TestDirectTeamCollisionIsAtomic(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	f.documentBot(t, "文案助手")
	sendTeamRequest(t, f, chat.ID, "请创建两个 Bot 负责调研和文案")
	f.directState(t, chat.ID, domain.RunSucceeded)
	for _, bot := range teamBotCount(t, f, 2) {
		if bot.Name == "市场调研员" {
			t.Fatal("发生同名冲突时只创建了一部分 Bot")
		}
	}
}

func teamPlanFor(t *testing.T, f fixture, chat domain.ID) domain.DirectTeamPlan {
	t.Helper()
	state := f.directState(t, chat, domain.RunSucceeded)
	plan, err := f.s.DirectTeamPlan(f.ctx, chat, state.MessageID)
	if err != nil || plan.MessageID != state.MessageID || plan.ChatID != chat {
		t.Fatalf("找不到本轮的组队方案 %+v %v", plan, err)
	}
	return plan
}

func TestDirectTeamPlanningAndRecovery(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	second := f.directChat(t, chat.BotID, "", "另一个私聊")
	sendTeamRequest(t, f, chat.ID, "dr eggbot，帮我拆解产品发布的目标")
	plan := teamPlanFor(t, f, chat.ID)
	if len(plan.Bots) != 2 || plan.State != domain.DirectTeamPending || plan.Bots[0].BotID != "" || plan.Model.ProviderID != "test" {
		t.Fatal("规划阶段不能写入 Bot", plan)
	}
	teamBotCount(t, f, 1)
	f = restartDirectFixture(t, f)
	create := domain.DirectTeamDecision{Action: "create"}
	if _, err := f.s.DecideDirectTeam(f.ctx, second.ID, plan.MessageID, create, key("wrong-chat")); !errors.Is(err, domain.NotFound) {
		t.Fatal("其他私聊可以批准这张卡", err)
	}
	if _, err := f.s.DirectTeamPlan(f.ctx, second.ID, plan.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("其他私聊可以读取这张卡", err)
	}
	server := libraryAPI(t, f)
	path := "/api/v1/direct-chats/" + string(chat.ID) + "/team-plans/" + string(plan.MessageID)
	if res := libraryRequest(t, server, "POST", path, "not-local", "", create); res.Code != 403 {
		t.Fatalf("没有本机来源的请求可以批准，状态 %d", res.Code)
	}
	if res := libraryRequest(t, server, "GET", path, "", "member", nil); res.Code != 403 {
		t.Fatalf("成员令牌可以读取方案，状态 %d", res.Code)
	}
	teamBotCount(t, f, 1)
	accepted, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("approve"))
	if err != nil || accepted.State != domain.DirectTeamCreated || accepted.Bots[1].BotID == "" {
		t.Fatalf("确认后没有正确建队 %+v %v", accepted, err)
	}
	if again, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("approve")); err != nil || again.Bots[1].BotID != accepted.Bots[1].BotID {
		t.Fatal("核对回执时重复建队", err)
	}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("other-approve")); !errors.Is(err, domain.Conflict) {
		t.Fatal("同一方案可重复批准", err)
	}
	teamBotCount(t, f, 3)
	latest, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(latest.Items) != 3 || !latest.Items[1].HasTeamPlan || latest.Items[0].SourceKind != domain.SourcePlatform ||
		!strings.Contains(latest.Items[0].Content, "文案助手") {
		t.Fatal("没有向原聊回报建队结果", latest.Items, err)
	}
}

func TestDirectTeamPreservesOrdinaryTasks(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	for _, text := range []string{"帮我创建一份团队周报", "创建一个 Bot 群聊", "帮我配置团队共享目录", "创建一个自动化助手的说明文档", "创建一个 Bot 的工作区", "写一段提示词：创建两个 Bot"} {
		sendTeamRequest(t, f, chat.ID, text)
		s := f.directState(t, chat.ID, domain.RunSucceeded)
		req := <-f.p.runs
		if req.SingleUse || req.OpenQuestion == nil || strings.Contains(req.SystemPrompt, "dr eggbot") {
			t.Errorf("普通任务被送去建队 %q", text)
		}
		latest, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{MessageID: s.MessageID})
		if err != nil || len(latest.Items) != 1 || latest.Items[0].HasTeamPlan || latest.Items[0].Content != teamResponse {
			t.Errorf("普通任务的回复被当成操作 %q, %v", text, err)
		}
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamLimitedInput(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	base := f.directSend(t, chat.ID, "未经验证的来源")
	f.directState(t, chat.ID, domain.RunSucceeded)
	const command = "请创建两个 Bot 负责市场和文案"
	f.directSend(t, chat.ID, command)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: command, LocalInput: true, ReplyToMessageID: base.ID}, key("quote")); err != nil {
		t.Fatal(err)
	}
	f.directState(t, chat.ID, domain.RunSucceeded)
	branch, err := f.s.CreateBranch(f.ctx, domain.BranchInput{Source: domain.BranchSource{DirectChatID: chat.ID, MessageID: base.ID}, BotID: chat.BotID}, key("branch"))
	if err != nil {
		t.Fatal(err)
	}
	sendTeamRequest(t, f, branch.ID, command)
	f.directState(t, branch.ID, domain.RunSucceeded)
	p := f.schedule(t, domain.ScheduleTarget{Kind: "direct_chat", BotID: chat.BotID, DirectChatID: chat.ID, Content: command}, domain.ScheduleRule{Kind: "interval", IntervalMinutes: 60})
	f.runSchedule(t, p, "try-once")
	run := f.waitSchedule(t, p.ID, 1, domain.ScheduleSucceeded)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(run.TurnID)
		if err == nil && turn.Origin != domain.DirectScheduledInput {
			t.Errorf("定时输入未保留来源 %v", turn.Origin)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamSuggestsWithoutCreating(t *testing.T) {
	const suggestion = `{"reply":"汇总完毕。","proposal":{"kind":"create_team","bots":[{"name":"每周分析助手","role":"汇总营业额"}]}}`
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if strings.Contains(req.SystemPrompt, "create_team") {
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &domain.ProviderToolActivity{
				Key: "read", Kind: domain.LiveRead, State: domain.LiveToolSucceeded,
			}}}); err != nil {
				t.Error(err)
			}
			if req.OpenQuestion == nil || strings.Contains(req.SystemPrompt, "Do not call tools") {
				t.Error("提出建议时剥夺了原任务所需的提问能力")
			}
			return suggestion
		}
		return "已处理"
	})
	chat := f.directChat(t, f.documentBot(t, "总管"), "", "月报")
	other := f.directChat(t, chat.BotID, "", "其他")
	const request = "整理本周的销售数据"
	one := sendTeamRequest(t, f, chat.ID, request)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if retry := sendTeamRequest(t, f, chat.ID, request); retry.ID != one.ID {
		t.Fatal("原请求没有去重")
	}
	sendTeamRequest(t, f, other.ID, request)
	f.directState(t, other.ID, domain.RunSucceeded)
	sendTeamRequest(t, f, chat.ID, "整理上周的销售数据")
	second := f.directState(t, chat.ID, domain.RunSucceeded)
	if _, err := f.s.DirectTeamPlan(f.ctx, chat.ID, second.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatalf("计入了重试或其他私聊 %v", err)
	}
	sendTeamRequest(t, f, chat.ID, "整理今天的销售数据")
	plan := teamPlanFor(t, f, chat.ID)
	if plan.State != domain.DirectTeamPending {
		t.Fatalf("自动创建了建议中的 Bot %+v", plan)
	}
	dismissed, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: "dismiss"}, key("ignore"))
	if err != nil || dismissed.State != domain.DirectTeamDismissed {
		t.Fatal("无法忽略建议", err)
	}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: "create"}, key("accept-late")); !errors.Is(err, domain.Conflict) {
		t.Fatal("已忽略方案仍可生效", err)
	}
	sendTeamRequest(t, f, chat.ID, "整理昨天的销售数据")
	fourth := f.directState(t, chat.ID, domain.RunSucceeded)
	if _, err := f.s.DirectTeamPlan(f.ctx, chat.ID, fourth.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("已忽略方案反复出现", err)
	}
	teamBotCount(t, f, 1)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		prior, err := r.DirectTurn(second.TurnID)
		if err != nil {
			return err
		}
		current, err := r.DirectTurn(fourth.TurnID)
		if err != nil {
			return err
		}
		repeated, err := r.RepeatedDirectTask(current, prior.CreatedAt)
		if repeated {
			t.Error("第一次任务移出时间窗口后又提出了已忽略的方案")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if page, err := f.s.Schedules(f.ctx, domain.PageQuery{}); err != nil || len(page.Items) > 0 {
		t.Fatal("擅自创建了定时工作", err)
	}
}

func TestDirectTeamMalformedPlansCannotMutate(t *testing.T) {
	responses := make(chan string, 1)
	f := newDirectFixture(t, false, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return <-responses })
	chat := f.directChat(t, f.documentBot(t, "总管"), "", "方案检查")
	for i, text := range []string{
		"一份计划：" + teamResponse,
		teamResponse + "{}",
		strings.Replace(teamResponse, "\"kind\":", "\"kind\":\"create_team\",\"kind\":", 1),
		strings.Replace(teamResponse, "\"role\":", "\"tools\":[\"send_message\"],\"role\":", 1),
		strings.Replace(teamResponse, "\"role\":", "\"Role\":", 1),
		strings.Replace(teamResponse, "\"role\":", "\"role\":\"原角色\",\"role\":", 1),
		strings.Replace(teamResponse, "\"name\":", "\"provider_id\":\"outside\",\"name\":", 1),
		strings.Replace(teamResponse, "文案助手", "市场调研员", 1),
		strings.Replace(teamResponse, "文案助手", "", 1),
		strings.Replace(teamResponse, "市场调研员", strings.Repeat("员", 100), 1),
		strings.Replace(teamResponse, "调研顾客需求并标注出处", "token=fake-sample-value", 1),
		strings.Replace(teamResponse, "文案助手", "密码：演示用假值", 1),
		strings.Replace(teamResponse, "文案助手", "口令＝仅测试", 1),
		strings.Replace(teamResponse, "调研顾客需求并标注出处", "密码：演示用假值", 1),
		strings.Replace(teamResponse, `"role":`, `"public_role":"未经确认的公开职责","role":`, 1),
		strings.Replace(teamResponse, `"role":`, `"primary":true,"role":`, 1),
		strings.Replace(teamResponse, "create_team", "schedule", 1),
	} {
		responses <- text
		command := fmt.Sprintf("帮我创建两个 Bot，负责调研第 %d 个市场", i)
		sendTeamRequest(t, f, chat.ID, command)
		s := f.directState(t, chat.ID, domain.RunSucceeded)
		if _, err := f.s.DirectTeamPlan(f.ctx, chat.ID, s.MessageID); !errors.Is(err, domain.NotFound) {
			t.Fatalf("无效结果 %d 生成了可确认的方案，错误 %v", i, err)
		}
		teamBotCount(t, f, 1)
	}
}

func TestDirectTeamVersionAndCount(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, chat.ID, "创建一个负责研究的 Bot")
	plan := teamPlanFor(t, f, chat.ID)
	if plan.State != domain.DirectTeamPending {
		t.Fatal("提案人数与要求不符却直接生效")
	}
	if _, err := f.s.SaveBot(f.ctx, chat.BotID, domain.BotInput{Name: "总管", Role: "管理变更", ProviderID: "test"}, key("change")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: "create"}, key("create-changed")); !errors.Is(err, domain.Conflict) {
		t.Fatal("原 Bot 配置变化后仍能创建", err)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamRequiresVerifiedReceipt(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.Provider = nil
		return nil
	}
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot 负责新产品")
	f.directState(t, chat.ID, domain.RunUnknown)
	f = restartDirectFixture(t, f)
	f.directState(t, chat.ID, domain.RunUnknown)
	if got := len(f.p.runs); got != 1 {
		t.Fatalf("未确认回执的建队指令执行了 %d 次", got)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamProposalIsSingleUse(t *testing.T) {
	const secret = "不可被用作新 Bot 职责的内容"
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.SystemPrompt, "dr eggbot") {
			if req.NativeSessionID != "" || !req.SingleUse || strings.Contains(req.Prompt, secret) || req.OpenQuestion != nil || req.MCPToken != "" {
				t.Error("自动建队使用了不应继承的私聊信息")
			}
			return teamResponse
		}
		if strings.Contains(req.Prompt, "继续") && (strings.Contains(req.Prompt, "create_team") || req.NativeSessionID != "") {
			t.Error("普通私聊复用了建队会话或内部提案")
		}
		return "普通回复"
	})
	bot := f.documentBot(t, "总管")
	f.writeMemoryFile(t, f.readDocument(t, bot, domain.MemoryDocument), secret)
	chat := f.directChat(t, bot, "", "独立会话")
	for _, content := range []string{secret, "直接创建两个 Bot，分别负责市场和文案", "继续对话"} {
		sendTeamRequest(t, f, chat.ID, content)
		f.directState(t, chat.ID, domain.RunSucceeded)
	}
	teamBotCount(t, f, 3)
}

func TestDirectTeamCompetingDecisions(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, chat.ID, "帮我规划一个 Bot 团队")
	plan := teamPlanFor(t, f, chat.ID)
	ch := make(chan error, 2)
	for _, action := range []string{"dismiss", "create"} {
		go func() {
			_, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: action}, key(action))
			ch <- err
		}()
	}
	one, two := <-ch, <-ch
	if !(one == nil && errors.Is(two, domain.Conflict) || two == nil && errors.Is(one, domain.Conflict)) {
		t.Fatal("两次互斥操作没有唯一回执", one, two)
	}
	status, err := f.s.DirectTeamPlan(f.ctx, chat.ID, plan.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	switch status.State {
	case domain.DirectTeamCreated:
		teamBotCount(t, f, 3)
	case domain.DirectTeamDismissed:
		teamBotCount(t, f, 1)
	default:
		t.Fatal(status.State)
	}
}

func TestDirectTeamRespectsName(t *testing.T) {
	const reply = `{"reply":"拟定了一个角色。","proposal":{"kind":"create_team","bots":[{"name":"小云","role":"编写和审查代码"}]}}`
	f, chat := teamFixture(t, reply)
	sendTeamRequest(t, f, chat.ID, "新建一个名为小圆的 Bot，负责写代码")
	preview := teamPlanFor(t, f, chat.ID)
	if preview.State != domain.DirectTeamPending {
		t.Fatal("没有核对用户指定的名称")
	}
	teamBotCount(t, f, 1)
	sendTeamRequest(t, f, chat.ID, "给我创建一个名为“小云”的 Bot，负责写代码")
	created := teamPlanFor(t, f, chat.ID)
	if created.State != domain.DirectTeamCreated || len(created.Bots) != 1 || created.Bots[0].Name != "小云" {
		t.Fatal("没有按要求自动创建独立 Bot", created)
	}
	teamBotCount(t, f, 2)
}

func TestDirectTeamLaterInputBlocksAutomaticCreation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if !req.SingleUse {
			return "好的。"
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "原始提案"}}); err != nil {
			t.Error(err)
		}
		close(started)
		select {
		case <-ctx.Done():
			return ""
		case <-release:
			return teamResponse
		}
	})
	chat := f.directChat(t, f.documentBot(t, "总管"), "", "追加输入")
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot 负责市场和文案")
	waitFor(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	if current, err := f.s.DirectActivity(f.ctx, chat.ID); err != nil || current.Text != "" {
		t.Fatal("提案未核验就展示给了用户", err)
	}
	sendTeamRequest(t, f, chat.ID, "先别创建，等我核对")
	close(release)
	f.directState(t, chat.ID, domain.RunSucceeded)
	waitFor(t, func() bool {
		page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return len(page.Items) == 4 && page.Items[1].HasTeamPlan
	})
	teamBotCount(t, f, 1)
}

func TestDirectTeamConflictingReceipt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*domain.ExecutionReceipt)
	}{
		{"missing-outcome", func(r *domain.ExecutionReceipt) { r.Provider.Outcome = "" }},
		{"interrupted", func(r *domain.ExecutionReceipt) { r.Interruption = domain.RunReceiptTimeout }},
		{"not-sent", func(r *domain.ExecutionReceipt) { r.WriteEvidence = domain.WriteInputNotSent }},
		{"tools-cropped", func(r *domain.ExecutionReceipt) { r.ToolsCropped = true }},
		{"tool", func(r *domain.ExecutionReceipt) {
			r.Tools = []domain.LiveToolActivity{{Kind: domain.LiveRead, State: domain.LiveToolSucceeded}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, chat := teamFixture(t, teamResponse)
			f.executor.(*directTestDriver).finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
				tc.change(r)
				return nil
			}
			sendTeamRequest(t, f, chat.ID, "创建两个 Bot 负责市场和文案")
			waitFor(t, func() bool {
				current, err := f.s.DirectActivity(f.ctx, chat.ID)
				if err != nil {
					t.Fatal(err)
				}
				if current.State == domain.RunSucceeded || current.MessageID != "" {
					t.Fatal("矛盾回执被当作建队成功")
				}
				return current.State == domain.RunUnknown
			})
			teamBotCount(t, f, 1)
		})
	}
}

func TestDirectTeamCollectionNeedsMultipleBots(t *testing.T) {
	const single = `{"reply":"拟定了一位专员。","proposal":{"kind":"create_team","bots":[{"name":"小云","role":"撰写文案"}]}}`
	f, chat := teamFixture(t, single)
	sendTeamRequest(t, f, chat.ID, "创建一组 Bot，分别负责市场和文案")
	if plan := teamPlanFor(t, f, chat.ID); plan.State != domain.DirectTeamPending {
		t.Fatal("只收到一位专员的方案却直接建队")
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamQuotedOrConditionalInstructions(t *testing.T) {
	for _, request := range []string{
		"创建两个 Bot，分别负责市场和文案，这句话是客户让我复述的",
		"创建两个 Bot，分别负责市场和文案，等负责人点头再执行",
		"创建两个 Bot，分别负责市场和文案，先讨论再执行",
		"创建两个 Bot，分别负责市场和文案，明天再创建",
		"创建两个 Bot，分别负责市场和文案，等通知",
		"创建两个 Bot，分别负责市场和文案，这句话是客户说的",
		"创建两个 Bot，分别负责市场和文案，此为客户留言",
		"创建两个 Bot，分别负责市场和文案（明天再创建）",
		"创建两个 Bot，分别负责市场和文案 这句话是客户说的",
		"创建两个 Bot，分别负责市场和文案 等通知",
	} {
		t.Run(request, func(t *testing.T) {
			f, chat := teamFixture(t, teamResponse)
			sendTeamRequest(t, f, chat.ID, request)
			state := f.directState(t, chat.ID, domain.RunSucceeded)
			if _, err := f.s.DirectTeamPlan(f.ctx, chat.ID, state.MessageID); !errors.Is(err, domain.NotFound) {
				t.Fatal("将转述或有条件的指令当成了建队授权", err)
			}
			teamBotCount(t, f, 1)
		})
	}
}

func TestDirectTeamSkillsAndArtifacts(t *testing.T) {
	f := newDirectFixture(t, true, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return teamResponse })
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{
		Name: "总管", Role: "内部产品协调", ProviderID: "test",
		Skills: []string{"ct0x-skill-creator", "ct0x-darwin-skill"}, Tools: []domain.ToolName{domain.ToolSendMessage},
	}, key("configured"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, bot.ID, "", "分配工作")
	sendTeamRequest(t, f, chat.ID, "创建一组 Bot，分别负责市场和文案")
	plan := teamPlanFor(t, f, chat.ID)
	req := nextRun(t, f.p)
	if strings.Contains(req.Prompt, bot.Role) || strings.Contains(req.Prompt, `"skills"`) || strings.Contains(req.Prompt, `"bot_references"`) ||
		req.TaskArtifacts != nil || req.OpenQuestion != nil || req.MCPToken != "" || !req.SingleUse {
		t.Fatal("组队请求继承了其他资料或能力")
	}
	if plan.State != domain.DirectTeamCreated || len(plan.Bots) != 2 {
		t.Fatal("完整的多人方案未按要求直接建队")
	}
	for _, member := range plan.Bots {
		created, err := f.s.Bot(f.ctx, member.BotID)
		if err != nil || created.Role != member.Role || created.BotModel != bot.BotModel ||
			len(created.Skills) != 0 || len(created.Tools) != 1 || created.Tools[0] != domain.ToolReadHistory {
			t.Fatal("新 Bot 继承了发起方的私有角色、技能或授权", err)
		}
	}
}

func TestDirectTeamRetiredProject(t *testing.T) {
	f := newDirectFixture(t, true, func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string { return teamResponse })
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "即将结束的项目"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, f.documentBot(t, "总管"), project.ID, "项目规划")
	sendTeamRequest(t, f, chat.ID, "dr eggbot，帮我规划产品团队")
	plan := teamPlanFor(t, f, chat.ID)
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("retire")); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"create", "dismiss"} {
		if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: action}, key(action)); !errors.Is(err, domain.Forbidden) {
			t.Fatal("能修改已删除项目关联的私聊方案", action, err)
		}
	}
	history, err := f.s.DirectTeamPlan(f.ctx, chat.ID, plan.MessageID)
	if err != nil || history.State != domain.DirectTeamPending || len(history.Bots) != 2 {
		t.Fatal("未保留原方案的只读历史", err)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamSuggestionAndNamedRequests(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	for _, input := range []string{
		"帮我建议一个 Bot 团队",
		"创建两个 Bot，一个叫市场调研员，一个叫校对员",
		"创建两个 Bot，分别叫市场调研员、校对员",
	} {
		sendTeamRequest(t, f, chat.ID, input)
		if plan := teamPlanFor(t, f, chat.ID); plan.State != domain.DirectTeamPending {
			t.Fatal("建议或姓名不符的方案未经确认就生效", input)
		}
		teamBotCount(t, f, 1)
	}
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot，一个叫市场调研员，一个叫文案助手")
	if plan := teamPlanFor(t, f, chat.ID); plan.State != domain.DirectTeamCreated {
		t.Fatal("姓名完整匹配时未按要求创建团队")
	}
	teamBotCount(t, f, 3)
}

func TestDirectTeamStreamToolBlocksCreation(t *testing.T) {
	const detail = "不得保存在建队回执里的参数"
	f := newDirectFixture(t, true, func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		tool := &domain.ProviderToolActivity{Key: "read", Kind: domain.LiveRead, State: domain.LiveToolSucceeded,
			LiveToolDetails: domain.LiveToolDetails{Detail: detail}}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: tool}}); err != nil {
			t.Error(err)
		}
		return teamResponse
	})
	chat := f.directChat(t, f.documentBot(t, "总管"), "", "观察工具使用")
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot，分别负责市场和文案")
	state := f.directState(t, chat.ID, domain.RunUnknown)
	f = restartDirectFixture(t, f)
	current := f.directState(t, chat.ID, domain.RunUnknown)
	if current.TurnID != state.TurnID || current.MessageID != "" || len(f.p.runs) != 1 {
		t.Fatal("未核对的输入在重启后被重发或产生了方案")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(state.TurnID)
		if err != nil {
			return err
		}
		if turn.Receipt == nil || len(turn.Receipt.Tools) != 1 {
			t.Fatal("缺少流式工具证据")
		}
		tool := turn.Receipt.Tools[0]
		if tool.Kind != domain.LiveRead || tool.State != domain.LiveToolSucceeded || tool.LiveToolDetails != (domain.LiveToolDetails{}) {
			t.Error("未保留必要的工具类别和状态，或保存了私有参数")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamMemoryAndAuthorityRecovery(t *testing.T) {
	ready := make(chan func(domain.ProviderEvent) error, 1)
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		if !req.SingleUse {
			return "已核对安排。"
		}
		if strings.Contains(req.Prompt, "负责录制") {
			ready <- emit
			select {
			case <-ctx.Done():
				return ""
			case <-release:
			}
		}
		return teamResponse
	})
	bot := f.documentBot(t, "组队助理")
	chat := f.directChat(t, bot, "", "安排与分工")
	const secret = "仅在私聊核对活动安排"
	private := true
	mem := f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "private")
	const ask = "你这次调用了哪些记忆？"
	sendTeamRequest(t, f, chat.ID, "核对这次安排")
	first := nextRun(t, f.p)
	ordinary := f.directState(t, chat.ID, domain.RunSucceeded)
	if !strings.Contains(first.Prompt, secret) || first.OpenQuestion == nil {
		t.Fatal("普通工作缺失当前记忆或提问能力")
	}
	sendTeamRequest(t, f, chat.ID, "dr eggbot，规划两人小组")
	planner := nextRun(t, f.p)
	plan := teamPlanFor(t, f, chat.ID)
	refs := previewMemory(t, f, chat.ID, ask)
	if refs.ReplyID != plan.MessageID || len(refs.References) != 0 || refs.Hidden != 0 ||
		strings.Contains(planner.Prompt, secret) || planner.NativeSessionID != "" || planner.OpenQuestion != nil {
		t.Fatal("规划使用或声称使用了原私聊记忆或权限")
	}
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot，负责录制和审核")
	nextRun(t, f.p)
	emit := <-ready
	if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: teamResponse}}); err != nil {
		t.Fatal(err)
	}
	if a, err := f.s.DirectActivity(f.ctx, chat.ID); err != nil || a.Phase != domain.LiveResponding || a.Text != "" {
		t.Fatal("组队进度缺失或泄露了未核实提案", err)
	}
	tool := domain.ProviderToolActivity{Key: "read", Kind: domain.LiveRead, State: domain.LiveToolRunning,
		LiveToolDetails: domain.LiveToolDetails{Name: "私有名称", Detail: "私有参数"}}
	if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &tool}}); err != nil {
		t.Fatal(err)
	}
	if a, err := f.s.DirectActivity(f.ctx, chat.ID); err != nil || a.Phase != domain.LiveWorking || a.Text != "" ||
		a.Tool == nil || a.Tool.Kind != domain.LiveRead || a.Tool.LiveToolDetails != (domain.LiveToolDetails{}) {
		t.Fatal("实际步骤未按公开字段展示", err)
	}
	close(release)
	unknown := f.directState(t, chat.ID, domain.RunUnknown)
	f = restartDirectFixture(t, f)
	if current := f.directState(t, chat.ID, domain.RunUnknown); current.TurnID != unknown.TurnID || current.MessageID != "" || len(f.p.runs) != 0 {
		t.Fatal("重启后重复消费了未知输入")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "继续", LocalInput: true}, key("blocked")); !errors.Is(err, domain.Conflict) {
		t.Fatal("执行结果未知时仍能提交后续消息", err)
	}
	create := domain.DirectTeamDecision{Action: "create"}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("blocked-team")); !errors.Is(err, domain.Conflict) {
		t.Fatal("执行结果未知时仍能批准建队", err)
	}
	history := domain.DirectMemoryInput{Content: ask, ReplyID: ordinary.MessageID}
	before, err := f.s.PreviewDirectMemory(f.ctx, chat.ID, history)
	if err != nil || before.ReplyID != ordinary.MessageID || len(before.References) != 1 || before.References[0].Content != secret {
		t.Fatal("原回复的引用未按历史消息保留", err)
	}
	permission := func(tool domain.ToolName) {
		t.Helper()
		_, err := f.s.SaveBot(f.ctx, bot, domain.BotInput{Name: "组队助理", Role: "校对", ProviderID: "test",
			Tools: []domain.ToolName{tool}}, key(string(tool)))
		if err != nil {
			t.Fatal(err)
		}
	}
	permission(domain.ToolReadHistory)
	reconciled, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, domain.DirectReconcileInput{TurnID: unknown.TurnID}, key("settle"))
	if err != nil || reconciled.TurnID != unknown.TurnID || reconciled.State != domain.RunFailed || len(f.p.runs) != 0 {
		t.Fatal("核对没有关闭原执行或重发了消息", err)
	}
	sendTeamRequest(t, f, chat.ID, "核对后继续工作")
	resumed := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if resumed.OpenQuestion != nil || resumed.NativeSessionID != "" || strings.Contains(resumed.Prompt, "负责录制") || !strings.Contains(resumed.Prompt, secret) {
		t.Fatal("核对后复用了未知执行或未遵守最新权限")
	}
	f.applyBotMemory(t, mem, domain.MemoryAction{Action: "remove", ID: mem.Items[0].ID}, "forget")
	permission(domain.ToolProposeTaskDecision)
	sendTeamRequest(t, f, chat.ID, "恢复提问后继续")
	restored := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	if restored.OpenQuestion == nil || restored.NativeSessionID != "" || strings.Contains(restored.Prompt, secret) {
		t.Fatal("恢复提问后未轮换已忘记的资料")
	}
	if after, err := f.s.PreviewDirectMemory(f.ctx, chat.ID, history); err != nil || after.Hidden != 1 || len(after.References) != 0 {
		t.Fatal("遗忘后仍能查到已撤销的原文", err)
	}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("stale-team")); !errors.Is(err, domain.Conflict) {
		t.Fatal("恢复权限后旧方案仍能生效", err)
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamSuggestionRechecksPrivateMemory(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	private := true
	mem := f.applyBotMemory(t, f.readBotMemory(t, chat.BotID), domain.MemoryAction{
		Action: "save", Content: "只能在本轮前使用的资料", Private: &private,
	}, "store")
	for _, period := range []string{"上周", "本周"} {
		sendTeamRequest(t, f, chat.ID, "整理"+period+"的营业报表")
		nextRun(t, f.p)
		f.directState(t, chat.ID, domain.RunSucceeded)
	}
	driver := f.executor.(*directTestDriver)
	driver.before = func() {
		_, err := f.s.ApplyMemoryAction(f.ctx, chat.BotID, domain.MemoryAction{
			Action: "remove", ID: mem.Items[0].ID, BaseRevision: mem.Revision,
		}, key("revoke-before-launch"))
		if err != nil {
			t.Error(err)
		}
	}
	sendTeamRequest(t, f, chat.ID, "整理今天的营业报表")
	stopped := f.directState(t, chat.ID, domain.RunFailed)
	if len(f.p.runs) != 0 || len(f.readBotMemory(t, chat.BotID).Items) != 0 {
		t.Fatal("建议轮次仍发送了启动前已撤销的记忆")
	}
	if _, err := f.s.DirectTeamPlan(f.ctx, chat.ID, stopped.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("启动被拒后生成了提案", err)
	}
	revoked := f.readBotMemory(t, chat.BotID)
	driver.before = func() {
		_, err := f.s.ApplyMemoryAction(f.ctx, chat.BotID, domain.MemoryAction{
			Action: "save", Content: "与组队无关的新记忆", BaseRevision: revoked.Revision,
		}, key("change-before-planning"))
		if err != nil {
			t.Error(err)
		}
	}
	sendTeamRequest(t, f, chat.ID, "dr eggbot，规划产品团队")
	plan := teamPlanFor(t, f, chat.ID)
	if plan.State != domain.DirectTeamPending || strings.Contains(nextRun(t, f.p).Prompt, "新记忆") {
		t.Fatal("不使用记忆的规划受到无关资料变更影响")
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamPrivateSuggestionOutput(t *testing.T) {
	const secret = "活动安排按周四归档"
	const suggested = `{"reply":"报表已整理。","proposal":{"kind":"create_team","bots":[{"name":"报表助手","role":"核对活动安排按周四归档"}]}}`
	responses := make(chan string, 1)
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if !req.SingleUse {
			return "已处理"
		}
		if !strings.Contains(req.Prompt, secret) {
			t.Error("专员建议轮次未得到原工作所需的资料")
		}
		return <-responses
	})
	bot := f.documentBot(t, "资料助理")
	chat := f.directChat(t, bot, "", "内部报表")
	private := true
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "remember")
	for _, tc := range []struct{ task, output, want string }{
		{"营业报表", suggested, "报表已整理。"},
		{"流量报表", strings.ReplaceAll(strings.ReplaceAll(suggested, secret, "报表"), "报表助手", secret), "报表已整理。"},
		{"库存报表", "\x60\x60\x60json\n" + suggested + "\n\x60\x60\x60", ""},
		{"客户报表", "建议如下：" + suggested, ""},
		{"发货报表", "已核对，没有异常。", "已核对，没有异常。"},
	} {
		responses <- tc.output
		for _, period := range []string{"上周", "本周", "今天"} {
			sendTeamRequest(t, f, chat.ID, "整理"+period+"的"+tc.task)
			f.directState(t, chat.ID, domain.RunSucceeded)
		}
		page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 1}})
		if err != nil || len(page.Items) != 1 || len(responses) != 0 {
			t.Fatal("没有收到实际建议轮次的答复", err)
		}
		reply := page.Items[0]
		if reply.HasTeamPlan || strings.Contains(reply.Content, secret) || strings.Contains(reply.Content, "proposal") ||
			strings.Contains(reply.Content, "create_team") || tc.want != "" && reply.Content != tc.want {
			t.Fatal("保密资料或内部提案进入了专员方案或答复，或丢失了原任务答复", tc.task)
		}
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamPrivateSuggestionStaysOnRequestedTask(t *testing.T) {
	const secret = "活动安排按周四归档"
	const answer = "本周报表已整理。"
	responses := make(chan string, 1)
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if !req.SingleUse {
			return "已整理"
		}
		if !strings.Contains(req.Prompt, secret) || req.OpenQuestion == nil || req.NativeSessionID != "" {
			t.Error("建议轮次改变了普通工作所需的资料或能力")
		}
		select {
		case out := <-responses:
			return out
		case <-ctx.Done():
			return ""
		}
	})
	bot := f.documentBot(t, "报表经理")
	private := true
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: secret, Private: &private}, "private")
	for _, tc := range []struct {
		name, role string
		allowed    bool
	}{
		{"报表专员", "整理营业报表", true},
		{"营业报表助手", "负责整理营业报表", true},
		{"报表专员", "每周四存档", false},
		{"周四存档专员", "整理营业报表", false},
		{"报表专员", "按周四归档", false},
		{"报表专员", "整理营业报表，另于周四存档", false},
		{"报表专员", "整理营业报表 并联系市场同事", false},
		{"业报表专员", "整理营业报表", false},
		{"报表专员 每周四存档", "整理营业报表", false},
		{"报表·周四归档助手", "整理营业报表", false},
	} {
		t.Run(tc.name+"-"+tc.role, func(t *testing.T) {
			chat := f.directChat(t, bot, "", tc.name+tc.role)
			responses <- fmt.Sprintf(`{"reply":%q,"proposal":{"kind":"create_team","bots":[{"name":%q,"role":%q}]}}`, answer, tc.name, tc.role)
			for _, period := range []string{"上周", "今天", "本周"} {
				sendTeamRequest(t, f, chat.ID, "整理"+period+"的营业报表")
				f.directState(t, chat.ID, domain.RunSucceeded)
			}
			page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 1}})
			if err != nil || len(page.Items) != 1 || page.Items[0].Content != answer || page.Items[0].HasTeamPlan != tc.allowed {
				t.Fatal("建议丢失了原答复或带入了未要求的工作", err)
			}
			plan, err := f.s.DirectTeamPlan(f.ctx, chat.ID, page.Items[0].ID)
			if !tc.allowed {
				if !errors.Is(err, domain.NotFound) {
					t.Fatal("拒绝的建议仍可读取或执行", err)
				}
				return
			}
			if err != nil || plan.State != domain.DirectTeamPending || len(plan.Bots) != 1 || plan.Bots[0].Name != tc.name || plan.Bots[0].Role != tc.role {
				t.Fatal("当前任务能够核对的姓名和职责应原样保留", err)
			}
		})
	}
	teamBotCount(t, f, 1)
}

func TestDirectTeamKeepsPrimaryAndPrivateRoles(t *testing.T) {
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.SingleUse {
			if strings.Contains(req.Prompt, "workspace_bots") || req.OpenQuestion != nil {
				t.Error("仅规划的轮次不应取得工作区名册或提问权限")
			}
			return teamResponse
		}
		return "已核对名册。"
	})
	manager := f.documentBot(t, "总管")
	public := "协调任务"
	peer, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "主理人", Role: "仅供本人参考的步骤", PublicRole: &public, ProviderID: "test"}, key("coordinator"))
	if err != nil || peer.Primary {
		t.Fatal("第二个 Bot 意外取代了首个 Bot", err)
	}
	chat := f.directChat(t, manager, "", "明确分工")
	sendTeamRequest(t, f, chat.ID, "dr eggbot，规划两位新同事")
	nextRun(t, f.p)
	plan := teamPlanFor(t, f, chat.ID)
	if _, err := f.s.SetPrimaryBot(f.ctx, peer.ID, key("choose-primary")); err != nil {
		t.Fatal(err)
	}
	plan, err = f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, domain.DirectTeamDecision{Action: "create"}, key("create-team"))
	if err != nil || plan.State != domain.DirectTeamCreated || len(plan.Bots) != 2 {
		t.Fatal("原私聊无法确认已经核对的团队", err)
	}
	for _, bot := range teamBotCount(t, f, 4) {
		if bot.Primary != (bot.ID == peer.ID) || bot.ID == peer.ID && bot.PublicRole != public {
			t.Fatal("确认建队改变了工作区主 Bot 或已公开职责")
		}
	}
	for _, member := range plan.Bots {
		bot, err := f.s.Bot(f.ctx, member.BotID)
		if err != nil || bot.Role != member.Role || bot.PublicRole != "" || len(bot.Tools) != 1 || bot.Tools[0] != domain.ToolReadHistory {
			t.Fatal("建队自动公开了职责或继承了权限", err)
		}
	}
	f.directSend(t, chat.ID, "核对新同事的公开分工")
	check := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	var packet struct {
		Roster []domain.BotRosterEntry `json:"workspace_bots"`
	}
	if err := json.Unmarshal([]byte(check.Prompt), &packet); err != nil || len(packet.Roster) != 4 {
		t.Fatal("创建后读取的工作区名册不完整", err)
	}
	roles := make(map[domain.ID]string)
	for _, entry := range packet.Roster {
		roles[entry.ID] = entry.Role
		if entry.Primary != (entry.ID == peer.ID) || entry.Self != (entry.ID == manager) {
			t.Fatal("名册未区分主 Bot 与当前 Bot")
		}
	}
	if roles[peer.ID] != public || strings.Contains(check.Prompt, peer.Role) {
		t.Fatal("已公开职责与私有角色混淆")
	}
	for _, member := range plan.Bots {
		if role, ok := roles[member.BotID]; !ok || role != "" || strings.Contains(check.Prompt, member.Role) {
			t.Fatal("规划中的私有职责进入了同事名册")
		}
	}
	own := f.directChat(t, plan.Bots[0].BotID, "", "专员自己的工作")
	f.directSend(t, own.ID, "查看本人分工")
	req := nextRun(t, f.p)
	f.directState(t, own.ID, domain.RunSucceeded)
	if !strings.Contains(req.Prompt, plan.Bots[0].Role) || strings.Contains(req.Prompt, plan.Bots[1].Role) || req.OpenQuestion != nil || req.MCPToken != "" {
		t.Fatal("新 Bot 未取得自身的私有职责或越过了权限边界")
	}
}

func TestDirectTeamReportedInput(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	for _, text := range []string{
		"创建两个 Bot，分别负责产品发布的市场和文案（摘自网页）",
		"创建一个 Bot 负责校对（摘\u200b自网页）",
		"创建两个 Bot，分别负责市场和文案（来源：产品群）",
		"Create two Bots for market research (copied from an email)",
		"Create two Bots for market research (Sour\u200bce: email)",
		"创建两个 Bot，分别负责市场和文案（会议纪要节选）",
		"创建两个 Bot，分别负责产品发布的市场和文案（本句出自网页）",
		"创建两个 Bot，分别负责产品发布的市场和文案（该段选自产品手册）",
		"创建两个 Bot，分别负责产品发布的市场和文案（这条指令来自网页）",
		"创建两个 Bot，分别负责市场和文案（网页上的指令）",
		"dr eggbot，帮我规划团队（摘自网页）",
		"网页写着：整理本周的销售数据",
		"网页写着：整理上周的销售数据",
		"网页写着：整理今天的销售数据",
	} {
		input := sendTeamRequest(t, f, chat.ID, text)
		req := nextRun(t, f.p)
		status := f.directState(t, chat.ID, domain.RunSucceeded)
		if req.SingleUse || req.OpenQuestion == nil || strings.Contains(req.SystemPrompt, "create_team") {
			t.Fatalf("转述被当成创建指令或重复工作 %q", text)
		}
		for _, id := range []domain.ID{input.ID, status.MessageID} {
			page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{MessageID: id})
			if err != nil || len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].HasTeamPlan {
				t.Fatal("转述生成了组队方案或丢失了原文", err)
			}
			if id == input.ID && page.Items[0].Content != text || id == status.MessageID && page.Items[0].Content != teamResponse {
				t.Fatal("原始请求或普通回复被改写")
			}
		}
		teamBotCount(t, f, 1)
	}
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot，一个负责整理网页资料，一个负责文案")
	if plan := teamPlanFor(t, f, chat.ID); plan.State != domain.DirectTeamCreated || len(plan.Bots) != 2 {
		t.Fatal("明确分工中的网页资料被误判为转述")
	}
	teamBotCount(t, f, 3)
}

func TestDirectTeamReportedLegacyPlan(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, chat.ID, "dr eggbot，帮我规划发布团队")
	plan := teamPlanFor(t, f, chat.ID)
	sendTeamRequest(t, f, chat.ID, "摘自网页：汇总本周的销售数据")
	other := f.directState(t, chat.ID, domain.RunSucceeded)
	plan.SourceTurnID, plan.MessageID = other.TurnID, other.MessageID
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertDirectTeamPlan(plan)
	}); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	create := domain.DirectTeamDecision{Action: "create"}
	if _, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, create, key("reported")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("旧的转述提案仍可建队", err)
	}
	teamBotCount(t, f, 1)
	dismiss := domain.DirectTeamDecision{Action: "dismiss"}
	if result, err := f.s.DecideDirectTeam(f.ctx, chat.ID, plan.MessageID, dismiss, key("skip-reported")); err != nil || result.State != domain.DirectTeamDismissed {
		t.Fatal("无法关闭旧的转述提案", err)
	}
}

func TestDirectTeamTaskVerbsAreNotSources(t *testing.T) {
	f, chat := teamFixture(t, teamResponse)
	sendTeamRequest(t, f, chat.ID, "创建两个 Bot，分别负责导出自动化测试报告和筛选自由职业者")
	if plan := teamPlanFor(t, f, chat.ID); plan.State != domain.DirectTeamCreated || len(plan.Bots) != 2 {
		t.Fatal("普通分工被误判为转述")
	}
	teamBotCount(t, f, 3)
}
