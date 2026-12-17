package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

func TestPeerDiscussionPublishesOnlyConclusion(t *testing.T) {
	for _, text := range []string{"你们私下讨论一下当前项目的技术栈，只告诉我最终结论", "讨论一下当前项目的技术栈，仅回复结论"} {
		t.Run(text, func(t *testing.T) {
			checkQuietDiscussion(t, text)
		})
	}
}

func checkQuietDiscussion(t *testing.T, text string) {
	t.Helper()
	root := directProjectRoot(t)
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	api := libraryAPI(t, f)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: text}, key("topic"))
	post := func(run budgetedDiscussionRun, target domain.Member, body string) domain.MessageResult {
		t.Helper()
		bus := f.s.Events().(*coordination.Events)
		stream := func(text string) {
			bus.PublishLiveActivity(f.scope, run.id.TurnID, run.id.MemberID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: text})
			for _, frame := range bus.LiveActivityFrames(f.scope, nil) {
				if frame.TurnID == run.id.TurnID && frame.Text != "" {
					t.Errorf("实时展示了后台发言 %q", frame.Text)
				}
			}
		}
		stream("我去问问")
		tools := checkPromptTools(t, f, run.id, run.request)
		if run.request.OpenQuestion != nil || slices.Contains(tools, domain.ToolProposeTaskDecision) ||
			slices.Contains(tools, domain.ToolPublishRunExplanation) || slices.Contains(tools, domain.ToolCreateTask) {
			t.Fatalf("私下讨论中出现公开发布或派工工具 %v", tools)
		}
		if turn := readTurn(t, run.request); !slices.Contains(tools, domain.ToolSendMessage) || turn.ProposalHeading != "" || turn.CanAsk {
			t.Error("私下交流应可发言且无需公开方案卡")
		}
		input := map[string]any{
			"idempotency_key": "contribution", "content": body, "recipient_member_ids": []domain.ID{target.ID},
		}
		if run.id.MemberID == b.ID {
			input["as_reply"] = true
		}
		sent, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, input)
		if err != nil {
			t.Fatal(err)
		}
		checkBudgetedDiscussionAudience(t, sent, target.ID)
		repeated, err := policyMCP[domain.MessageResult](t, api, run.request.MCPToken, domain.ToolSendMessage, input)
		if err != nil || repeated.Message.ID != sent.Message.ID {
			t.Fatalf("重试未能取得已有发言 %v", err)
		}
		stream("我已经发给队友。")
		if _, err := budgetedDiscussionPost(f, run.id, "repeat", "我已经发给队友了。"); err == nil {
			t.Error("本轮已送达，不应再次汇报")
		}
		return sent
	}
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if _, err := budgetedDiscussionPost(f, first.id, "bad-target", "无效收件人", a.ID); err == nil {
		t.Fatal("允许向自己发送讨论")
	}
	opening := post(first, b, "React 加 Java 能复用现有规则，你怎么看？")
	first.finish <- "我已经把技术栈梳理发给科技了，下面是我的判断，等科技补充后我们再合并结论。"
	peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
	if !strings.Contains(peer.request.Prompt, opening.Message.Content) {
		t.Fatal("队友没有收到观点")
	}
	if prompt := readTurn(t, peer.request).Instructions; !strings.Contains(prompt, "initiator privately") || strings.Contains(prompt, "last point") {
		t.Error("私下答复未说明意见只交回发起人")
	}
	response := post(peer, a, "我同意复用现有规则，建议补测两端一致性。")
	if response.Message.ReplyToMessageID != opening.Message.ID {
		t.Fatal("未接续队友发言")
	}
	peer.finish <- "我已经回了天然。"
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if !strings.Contains(last.request.Prompt, response.Message.Content) {
		t.Fatal("发起人没有收到队友观点")
	}
	tools := checkPromptTools(t, f, last.id, last.request)
	if slices.Contains(tools, domain.ToolSendMessage) || !slices.Contains(tools, domain.ToolReadHistory) {
		t.Errorf("汇总轮应保留历史回读并收回发言工具，得到 %v", tools)
	}
	if _, err := budgetedDiscussionPost(f, last.id, "extra", "还有其他建议吗？", b.ID); !errors.Is(err, domain.Forbidden) {
		t.Errorf("汇总轮不应允许另行发送消息，得到 %v", err)
	}
	turn := readTurn(t, last.request)
	prompt := turn.Instructions
	if !strings.Contains(prompt, "disagreements") || !strings.Contains(prompt, "<opinion>") ||
		strings.Contains(prompt, "send_message") || strings.Contains(prompt, "last point") || turn.ProposalHeading != "" || turn.CanAsk {
		t.Error("汇总轮应只引导发布结论和分歧")
	}
	const decision = "保留现有技术栈，补测两端一致性。"
	last.finish <- decision
	awaitBudgetedDiscussionLedger(t, f, opening.Message, 1)
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range page.Items {
		got = append(got, m.Content)
	}
	slices.Reverse(got)
	want := []string{source.Message.Content, decision}
	if !slices.Equal(got, want) {
		t.Fatalf("频道消息 = %q，期望 %q", got, want)
	}
	if page.Items[0].ReplyToMessageID != source.Message.ID {
		t.Fatal("没有引用用户原话发布结论")
	}
	inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].ID != page.Items[0].ID {
		t.Fatalf("后台讨论产生了额外未读消息 %+v %v", inbox, err)
	}
	for _, text := range []string{"React 加 Java", "我同意复用现有规则", "等科技补充"} {
		matches, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: text})
		if err != nil || len(matches.Items) > 0 {
			t.Errorf("搜索命中后台消息 %q %v", text, err)
		}
	}
	for _, turn := range []domain.ID{first.id.TurnID, peer.id.TurnID} {
		run, err := f.s.AgentRun(f.ctx, turn)
		if err != nil || run.Reply != nil || run.ReplyMessageID != "" || len(run.Messages) != 0 || run.Receipt == nil || run.Receipt.Text != "" {
			t.Errorf("后台讨论出现在公开答复中 %s %v", turn, err)
		}
	}
}

func TestPeerDiscussionKeepsSeparateAnswers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		asReply bool
		partial bool
	}{
		{"separate conclusion", false, false},
		{"partial delivery", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			a := f.member(t, "甲", domain.Permanent)
			b := f.member(t, "乙", domain.Permanent)
			targets := []domain.ID{b.ID}
			if tc.partial {
				c := f.member(t, "丙", domain.Permanent)
				targets = append(targets, c.ID)
				budgetedDiscussionChannel(t, f, 1)
			}
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: "听听大家的看法，也告诉我你的结论。", RecipientMemberIDs: []domain.ID{a.ID}}, key("separate"))
			root := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			sent, err := policyMCP[domain.MessageResult](t, api, root.request.MCPToken, domain.ToolSendMessage, domain.ToolSendMessageInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, Content: "你觉得呢？", RecipientMemberIDs: targets, AsReply: tc.asReply,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkBudgetedDiscussionAudience(t, sent, b.ID)
			const final = "我还是喜欢「书屿」。"
			root.finish <- final
			peer := takeBudgetedDiscussionRuns(t, ready, f.scope, b)[b.ID]
			peer.finish <- "我也喜欢。"
			run := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
			if run.Reply == nil || run.Reply.Content != final {
				t.Fatal("漏掉单独答复")
			}
		})
	}
}

func TestPeerDiscussionPublishesOpinionsOnce(t *testing.T) {
	for _, partial := range []bool{false, true} {
		name := "all recipients"
		if partial {
			name = "partial delivery"
		}
		t.Run(name, func(t *testing.T) {
			root := directProjectRoot(t)
			writeProjectFile(t, root, "runtime", "active")
			f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
			api := libraryAPI(t, f)
			a := f.member(t, "接话成员", domain.Permanent)
			b := f.member(t, "系统开发", domain.Permanent)
			c := f.member(t, "架构评审", domain.Permanent)
			if partial {
				budgetedDiscussionChannel(t, f, 1)
			}
			setChatDefault(t, f, a.ID, "choose")
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			source := f.message(t, domain.MessageInput{Content: "你们讨论一下当前项目的技术栈"}, key("topic"))
			first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
			if turn := readTurn(t, first.request); turn.ProposalHeading != "## 方案" || strings.Contains(turn.Instructions, "last point") {
				t.Error("公开讨论首轮可展示方案，无需回应前一位成员")
			}
			bus := f.s.Events().(*coordination.Events)
			bus.PublishLiveActivity(f.scope, first.id.TurnID, a.ID, domain.ProviderActivity{
				Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{Key: "read", Kind: domain.LiveRead, State: domain.LiveToolRunning},
			})
			bus.PublishLiveActivity(f.scope, first.id.TurnID, a.ID, domain.ProviderActivity{Phase: domain.LiveResponding, Text: "接下来我将查阅代码"})
			frames := bus.LiveActivityFrames(f.scope, nil)
			if len(frames) != 1 || frames[0].Text != "" || len(frames[0].Tools) != 1 || frames[0].Tools[0].Kind != domain.LiveRead {
				t.Fatal("发布前的文字应留在后台，同时保留真实步骤")
			}
			if _, err := budgetedDiscussionPost(f, first.id, "status", "我正在等待其他成员回复。", b.ID); err == nil {
				t.Fatal("过程汇报不应作为讨论邀请")
			}
			const opinion = "前端可以沿用现有框架。你们怎么看运行时的成本？"
			input := map[string]any{
				"idempotency_key": "opinion", "content": "用户想让我们分析选型。我先阅读代码，" + opinion,
				"recipient_member_ids": []domain.ID{b.ID, c.ID},
			}
			if partial {
				input["as_reply"] = true
			}
			opening, err := policyMCP[domain.MessageResult](t, api, first.request.MCPToken, domain.ToolSendMessage, input)
			if err != nil || opening.Message.Content != opinion || opening.Message.ReplyToMessageID != source.Message.ID ||
				!slices.Equal(opening.Message.RecipientMemberIDs, []domain.ID{b.ID, c.ID}) {
				t.Fatalf("首条观点或原话关联错误 %+v %v", opening, err)
			}
			members := []domain.Member{b, c}
			if partial {
				members = members[:1]
			}
			if len(opening.Deliveries) != len(members) {
				t.Fatal("邀请与实际投递不匹配")
			}
			replay, err := policyMCP[domain.MessageResult](t, api, first.request.MCPToken, domain.ToolSendMessage, input)
			if err != nil || replay.Message.ID != opening.Message.ID {
				t.Fatalf("重试产生第二条观点 %v", err)
			}
			if _, err := budgetedDiscussionPost(f, first.id, "new", "已邀请队友。"); err == nil {
				t.Fatal("已经发言的成员不应再发布回执")
			}
			first.finish <- "我已经把观点发给同事了。" + opinion
			peers := takeBudgetedDiscussionRuns(t, ready, f.scope, members...)
			if !partial && peers[b.ID].request.CWD == peers[c.ID].request.CWD {
				t.Fatal("两名受邀成员共用工作目录")
			}
			points := map[domain.ID]string{b.ID: "保留规则引擎能节省迁移成本。", c.ID: "我反对保留双进程，内存开销太高。"}
			for _, member := range members {
				req := peers[member.ID].request
				if prompt := readTurn(t, req).Instructions; !strings.Contains(prompt, "last point") || !strings.Contains(prompt, "<opinion>") {
					t.Error("公开讨论受邀者应回应上一条观点并可标明正式答复")
				}
				if req.CWD == root || projectFileText(t, req.CWD, "runtime") != "active" {
					t.Fatal("讨论时没有在副本查阅当前项目")
				}
				writeProjectFile(t, req.CWD, "private", "未经允许的修改")
				if !strings.Contains(req.Prompt, source.Message.Content) || !strings.Contains(req.Prompt, opinion) {
					t.Fatal("队友没有收到用户原话和邀请者观点")
				}
				if member.ID == b.ID {
					peers[member.ID].finish <- "我来补充。<opinion>" + points[member.ID] + "</opinion>等待大家回复。"
				} else {
					peers[member.ID].finish <- "我已把建议发给队友，" + points[member.ID] + "等其他成员回复后再说。"
				}
			}
			awaitBudgetedDiscussionLedger(t, f, opening.Message, len(members))
			if _, err := os.Stat(filepath.Join(root, "private")); !os.IsNotExist(err) {
				t.Fatal("讨论中的写入进入项目")
			}
			run := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
			if run.ReplyMessageID != opening.Message.ID || run.Receipt == nil || run.Receipt.Text != "" {
				t.Fatal("已发表的观点与本轮答复不一致")
			}
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
			if err != nil {
				t.Fatal(err)
			}
			seen := make(map[domain.ID]int)
			for _, item := range history.Items {
				if item.SourceKind != domain.SourceMember {
					continue
				}
				seen[item.SenderID]++
				if item.ID == opening.Message.ID && item.Content == opinion {
					continue
				}
				if item.Content != points[item.SenderID] || item.ReplyToMessageID != opening.Message.ID {
					t.Errorf("频道出现协调消息或引用错误 %+v", item)
				}
			}
			if seen[a.ID] != 1 || len(seen) != 1+len(members) {
				t.Errorf("发言人数或次数错误 %v", seen)
			}
			for _, member := range members {
				page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: points[member.ID]})
				if err != nil || len(page.Items) != 1 || seen[member.ID] != 1 {
					t.Errorf("受邀者观点应进入历史一次 %v", err)
				}
			}
			inbox, err := f.s.InboxMessages(f.ctx, f.scope, "", false, domain.PageQuery{})
			if err != nil || len(inbox.Items) != len(members)+1 {
				t.Errorf("未读与公开发言不一致 %+v %v", inbox, err)
			}
		})
	}
}

func TestPeerDiscussionRelaysPrivateAnswerWithoutSendTool(t *testing.T) {
	f := newFixture(t)
	lead, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "发起人", ProviderID: "test", Tools: []domain.ToolName{domain.ToolReadHistory},
	}, key("lead"))
	if err != nil {
		t.Fatal(err)
	}
	peer := f.member(t, "评审", domain.Permanent)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{
		Content: "请私下讨论一下技术栈，只告诉我结论", RecipientMemberIDs: []domain.ID{lead.ID, peer.ID},
	}, key("private"))
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	prompt := readTurn(t, first.request).Instructions
	if strings.Contains(prompt, "send_message") || strings.Contains(prompt, "invite") || !strings.Contains(prompt, "selected teammates") {
		t.Error("没有发送工具时应说明平台会将答复交给指定队友")
	}
	const point = "现有数据存储能复用，建议保留。"
	first.finish <- point
	reply := takeBudgetedDiscussionRuns(t, ready, f.scope, peer)[peer.ID]
	if !strings.Contains(reply.request.Prompt, point) {
		t.Fatal("指定队友未收到私下观点")
	}
	reply.finish <- "我同意。"
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	last.finish <- "保留现有数据存储。"
}

func TestPeerDiscussionPrivateRecipientsReturnOneConclusion(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "第一位指定成员", domain.Permanent)
	left := f.member(t, "评审甲", domain.Permanent)
	right := f.member(t, "评审乙", domain.Permanent)
	other := f.member(t, "未指定成员", domain.Permanent)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{
		Content:            "请在后台讨论一下数据存储方案，只告诉我最终结论",
		RecipientMemberIDs: []domain.ID{lead.ID, left.ID, right.ID},
	}, key("private"))
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	if _, err := budgetedDiscussionPost(f, first.id, "substitute", "可以保留现有数据库。", left.ID, other.ID); err == nil {
		t.Fatal("误用未指定成员替代指定评审")
	}
	invite := mustBudgetedDiscussionPost(t, f, first, "private", "我建议改用独立进程。", left.ID, right.ID)
	checkBudgetedDiscussionAudience(t, invite, left.ID, right.ID)
	first.finish <- "等同事补充。"
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, left, right)
	const x = "分进程需要多一次序列化。"
	const y = "存储只在本机使用。"
	response := mustBudgetedDiscussionPost(t, f, runs[left.ID], "comment", x, lead.ID)
	if len(response.Deliveries) > 0 {
		t.Fatal("其他受邀成员还未发言时提前唤醒了发起人")
	}
	runs[left.ID].finish <- "已交流。"
	runs[right.ID].finish <- y
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, lead)[lead.ID]
	for _, text := range []string{source.Message.Content, x, y} {
		if !strings.Contains(last.request.Prompt, text) {
			t.Errorf("私下意见或用户原话缺失 %q", text)
		}
	}
	const result = "保留现有本地存储，以减少进程间开销。"
	last.finish <- result
	awaitBudgetedDiscussionLedger(t, f, invite.Message, 2)
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 2 || page.Items[0].Content != result || page.Items[0].ReplyToMessageID != source.Message.ID {
		t.Fatalf("私下交流产生多条公开发言 %+v %v", page, err)
	}
	for _, peer := range runs {
		run, err := f.s.AgentRun(f.ctx, peer.id.TurnID)
		if err != nil || run.Trigger != nil || run.Receipt == nil || run.Receipt.Text != "" {
			t.Fatalf("后台讨论泄漏到详情 %v", err)
		}
	}
}

func TestPeerDiscussionLeavesOtherMessagesPublic(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"你们两个自己讨论一下确定一个比较合适的名字", "讨论一下当前项目的技术栈", "你们先不要讨论，等我补充。", "“你们讨论一下技术栈”是我刚才的原话", "你们讨论过哪些问题？",
		"你们讨论的结论是什么？", "你们讨论一下，分别在群里发言", "请公开讨论一下技术栈",
	} {
		source := f.message(t, domain.MessageInput{Content: text}, key(text))
		run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		run.finish <- "本轮直接答复"
		got := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
		if got.Reply == nil || got.Reply.Content != "本轮直接答复" {
			t.Fatalf("误将请求 %q 转为后台讨论", text)
		}
	}
}

func TestPeerDiscussionKeepsPrivateInputSeparate(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "牵头人", domain.Permanent)
	b := f.member(t, "评审", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	driver := &steerFixtureProvider{testProvider: f.p, inbox: make(chan domain.SteerRequest, 1),
		receipt: domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: fixtureSteerTarget.NativeTurnID}}
	service, err := platform.New(f.serviceConfig, f.db, driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	ready := budgetedDiscussionProvider(f)
	first := f.routedMessage(t, domain.MessageInput{Content: "版本号是多少？"}, key("version"), fixtureRouteSpec{})
	private := f.routedMessage(t, domain.MessageInput{Content: "私下讨论一下升级风险"}, key("private"), fixtureRouteSpec{})
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	version := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	if !strings.Contains(version.request.Prompt, first.Message.Content) || strings.Contains(version.request.Prompt, private.Message.Content) {
		t.Fatal("私下讨论合入了普通问题")
	}
	version.finish <- "当前为第二版。"
	open := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	driver.active.Store(&open.request)
	extra := f.message(t, domain.MessageInput{SteerTurnID: open.id.TurnID, Content: "也要考虑兼容性。"}, key("extra"))
	waitFor(t, func() bool {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: extra.Message.ID})
		return err == nil && len(page.Items) == 1 && page.Items[0].Route != nil && page.Items[0].Route.SteerState == domain.SteerStateRejected
	})
	invite := mustBudgetedDiscussionPost(t, f, open, "invite", "新协议可能不接受旧版消息。", b.ID)
	open.finish <- "已告知评审。"
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	if len(driver.inbox) != 0 || !strings.Contains(runs[a.ID].request.Prompt, extra.Message.Content) {
		t.Fatal("追加输入应独立排队，不能拼入私聊")
	}
	runs[a.ID].finish <- "兼容性会单独核对。"
	runs[b.ID].finish <- "新版本已经支持旧格式。"
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	last.finish <- "确认兼容，可升级。"
	awaitBudgetedDiscussionLedger(t, f, invite.Message, 1)
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 6 || history.Items[0].ReplyToMessageID != private.Message.ID {
		t.Fatalf("追加输入改变了私聊可见范围 %+v %v", history, err)
	}
}

func TestPeerDiscussionPreservesTechnicalOpinions(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "开发", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, opinion := range []struct{ key, body, want string }{
		{"protocol", "发送前的说明。<opinion>用户要求我们分析的指标是等待响应的时间。\n\n我会检查请求队列，确认是否发生阻塞。</opinion>已通知成员。", "用户要求我们分析的指标是等待响应的时间。\n\n我会检查请求队列，确认是否发生阻塞。"},
		{"technical", "我会检查返回码，等待响应超时后只重试幂等请求。", "我会检查返回码，等待响应超时后只重试幂等请求。"},
		{"quote", "> 我正在等待回复。\n\n这个提示来自 `pending` 状态。", "> 我正在等待回复。\n\n这个提示来自 `pending` 状态。"},
	} {
		source := f.message(t, domain.MessageInput{Content: "请讨论一下 " + opinion.key}, key(opinion.key))
		first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		first.finish <- opinion.body
		run := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
		if run.Reply == nil || run.Reply.Content != opinion.want || run.Reply.ReplyToMessageID != source.Message.ID {
			t.Fatalf("观点被错误裁剪 %+v", run.Reply)
		}
	}
}

func TestPeerDiscussionReturnsConsensusAtInviteLimit(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "牵头人", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	members := []domain.Member{a}
	recipients := []domain.ID{a.ID}
	for _, name := range []string{"系统", "客户端", "后端", "产品"} {
		member := f.member(t, name, domain.Permanent)
		members = append(members, member)
		recipients = append(recipients, member.ID)
	}
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: "大家私下讨论发布方案", RecipientMemberIDs: recipients}, key("private"))
	first := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	invite := mustBudgetedDiscussionPost(t, f, first, "invite", "可以分批发布。", recipients[1:]...)
	checkBudgetedDiscussionAudience(t, invite, recipients[1:]...)
	first.finish <- ""
	seen := make(map[domain.ID]bool)
	for range members[1:] {
		select {
		case run := <-ready:
			if seen[run.id.MemberID] || !slices.Contains(recipients[1:], run.id.MemberID) {
				t.Fatal("提前汇总或重复唤醒")
			}
			seen[run.id.MemberID] = true
			run.finish <- "同意分批发布。"
		case <-time.After(4 * time.Second):
			t.Fatal("受邀成员未被唤醒")
		}
	}
	last := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
	last.finish <- "建议分批发布，先验证首批结果。"
	awaitBudgetedDiscussionLedger(t, f, invite.Message, 4)
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(page.Items) != 2 || page.Items[0].ReplyToMessageID != source.Message.ID {
		t.Fatalf("邀请额度用完时没有保留一条结论 %+v %v", page, err)
	}
}

func TestPeerDiscussionKeepsSoloChatLive(t *testing.T) {
	for _, tc := range []struct {
		text           string
		targeted, live bool
	}{
		{"聊聊存储引擎的特点。", true, true},
		{"请聊聊你对缓存的看法。", false, true},
		{"大家一起聊聊存储方案。", false, false},
		{"你和同事聊聊错误恢复。", true, false},
		{"请讨论一下两种方案的优缺点。", true, false},
		{"私下聊聊这个方案。", true, false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := newFixture(t)
			a := f.member(t, "接话人", domain.Permanent)
			setChatDefault(t, f, a.ID, "choose")
			f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				for _, chunk := range []string{"写入较少时，", "本地存储足够。"} {
					if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveResponding, Text: chunk}}); err != nil {
						return receipt, err
					}
					receipt.Text += chunk
					frames := f.s.Events().(domain.LiveActivityBus).LiveActivityFrames(f.scope, nil)
					want := ""
					if tc.live {
						want = receipt.Text
					}
					if len(frames) != 1 || frames[0].MemberID != a.ID || frames[0].Text != want || frames[0].Closed {
						t.Errorf("实时正文应为 %q，实际帧为 %+v", want, frames)
					}
				}
				end := time.Now().UTC()
				receipt.FinishedAt = &end
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			input := domain.MessageInput{Content: tc.text}
			if tc.targeted {
				input.RecipientMemberIDs = []domain.ID{a.ID}
			}
			source := f.message(t, input, key("chat"))
			run := waitForContextRun(t, f, f.scope, a.ID, source.Message.ID)
			if run.Reply == nil || run.Reply.Content != "写入较少时，本地存储足够。" {
				t.Fatal("未保留完整答复")
			}
		})
	}
}

func TestPeerDiscussionSeparatesQuotedInvitations(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, a.ID, "choose")
	root := f.routedMessage(t, domain.MessageInput{Content: "移除本地缓存", RecipientMemberIDs: []domain.ID{"unavailable"}}, key("root"), fixtureRouteSpec{})
	ready := budgetedDiscussionProvider(f)
	texts := []string{"已有性能记录吗？", "你们一起讨论一下，取消缓存会怎样", "私下讨论一下缓存策略", "旧数据还在吗？"}
	for _, content := range texts {
		f.routedMessage(t, domain.MessageInput{Content: content, ReplyToMessageID: root.Message.ID}, key(content), fixtureRouteSpec{})
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, text := range texts {
		run := takeBudgetedDiscussionRuns(t, ready, f.scope, a)[a.ID]
		if got := runInput(t, run.request); got != text {
			t.Fatalf("同一引用的普通问题和讨论投递错位，收到 %q，预期 %q", got, text)
		}
		run.finish <- "可以保留缓存。"
	}
}
