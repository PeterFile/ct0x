package platform_test

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

const pairRequest = "你们两个分别在项目根目录写下你们认为最值得优化的点"

func TestIndependentReplies(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	budgetedDiscussionChannel(t, f, 1)
	ready := budgetedDiscussionProvider(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: pairRequest}
	source := f.message(t, in, key("pair")).Message
	if f.message(t, in, key("pair")).Message.ID != source.ID {
		t.Fatal("重复发送生成了另一条原话")
	}
	routed := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	checkBudgetedDiscussionAudience(t, domain.MessageResult{Message: routed}, a.ID, b.ID)
	runs := takeBudgetedDiscussionRuns(t, ready, f.scope, a, b)
	for _, run := range runs {
		if !strings.Contains(run.request.Prompt, pairRequest) {
			t.Fatal("未收到用户原话")
		}
	}
	if _, err := budgetedDiscussionPost(f, runs[a.ID].id, "repeat", "请你也回答", b.ID); err == nil {
		t.Fatal("分别答复时又唤醒了对方")
	}
	runs[a.ID].finish <- "我选自动化验证。"
	runs[b.ID].finish <- "我选内存管理。"
	for id, text := range map[domain.ID]string{a.ID: "我选自动化验证。", b.ID: "我选内存管理。"} {
		run := waitForContextRun(t, f, f.scope, id, source.ID)
		if run.Reply == nil || run.Reply.Content != text || run.Reply.ReplyToMessageID != source.ID || run.Reply.SenderID != id {
			t.Fatalf("没有独立回复用户原话 %+v", run.Reply)
		}
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 3 {
		t.Fatalf("频道应只有原话和两条答复 %+v %v", history, err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 0 {
		t.Fatalf("分别答复不应新建任务 %+v %v", tasks, err)
	}
}

func TestIndependentRepliesInSharedProject(t *testing.T) {
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), directProjectRoot(t))
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	source := f.message(t, domain.MessageInput{Content: pairRequest}, key("pair")).Message
	routed := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	checkBudgetedDiscussionAudience(t, domain.MessageResult{Message: routed}, a.ID, b.ID)
	for _, id := range []domain.ID{a.ID, b.ID} {
		waitForContextRun(t, f, f.scope, id, source.ID)
	}
}

func TestIndependentReplyRecipients(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	check := func(in domain.MessageInput, want ...domain.ID) {
		t.Helper()
		result, err := f.completeFixtureRoute(f.ctx, f.message(t, in, key(in.Content)))
		if err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 {
			route := result.Message.Route
			if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 || !strings.Contains(route.Detail, "@") {
				t.Fatalf("应请用户指明两位成员 %+v", route)
			}
			return
		}
		checkBudgetedDiscussionAudience(t, result, want...)
	}
	for _, text := range []string{
		"请你们两位各自说说改进建议", "你俩每人写一份总结", "你们俩，分别给出优先级",
		"你们两位在项目根目录分别写下建议", "你们两个分别在根目录写下建议，不要覆盖现有文件",
	} {
		check(domain.MessageInput{Content: text}, a.ID, b.ID)
	}
	for _, text := range []string{
		"你们两个讨论一下技术栈", "你们两个分别讨论一下技术栈", "你们两个别分别写文档",
		"你们两个分别不要写入目录", "如果有时间，你们两个分别写一份", "“" + pairRequest + "”是之前的要求",
		"你们两个分别在目录里不要写入", "你们两个分别在群里讨论后写下结论",
		"你们两个分别在根目录别写文件", "你们两个分别在根目录勿写新文件", "你们两个分别写过什么文件",
		pairRequest + "是上次的要求，现在先别写", "你们两个分别在根目录写下建议，目前仅作讨论",
		"你们两个分别在根目录写下建议，这只是个例子", "你们两个分别在根目录写下建议，先别执行",
		"上次说你们两个分别写，总结一下进展", "你们两个分别写一份可以吗？", "先别开工，你们两个分别写一份",
	} {
		check(domain.MessageInput{Content: text}, a.ID)
	}
	check(domain.MessageInput{Content: "你们两位分别写一份", RecipientMemberIDs: []domain.ID{b.ID}}, b.ID)
	quoted := f.message(t, domain.MessageInput{Content: "旧话题"}, key("old"))
	check(domain.MessageInput{Content: "你们俩分别说说", ReplyToMessageID: quoted.Message.ID}, a.ID)
	c := f.member(t, "第三人", domain.Permanent)
	check(domain.MessageInput{Content: pairRequest})
	check(domain.MessageInput{Content: "你们两个各自写一下", RecipientMemberIDs: []domain.ID{b.ID, c.ID}}, b.ID, c.ID)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{AllowedWorkerIDs: []domain.ID{a.ID, b.ID}}, key("restrict")); err != nil {
		t.Fatal(err)
	}
	blocked := f.message(t, domain.MessageInput{Content: pairRequest, RecipientMemberIDs: []domain.ID{a.ID, c.ID}}, key("blocked"))
	got, err := f.completeFixtureRoute(f.ctx, blocked)
	if err != nil || got.Message.Route.Status != domain.MessageRouteUnavailable || len(got.Message.Route.RecipientMemberIDs) != 0 {
		t.Fatalf("未核验两名指定成员的资格 %+v %v", got.Message.Route, err)
	}
}

func TestIndependentRepliesKeepOriginalPair(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "天然", domain.Permanent)
	b := f.member(t, "科技", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	source := f.message(t, domain.MessageInput{Content: pairRequest}, key("pair"))
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	c := f.member(t, "新人", domain.Permanent)
	for _, change := range []string{"", "retry", "choose"} {
		if change != "" {
			input := domain.RerouteMessageInput{}
			if change == "choose" {
				input.RecipientMemberIDs = []domain.ID{a.ID, c.ID}
			}
			if _, err := f.s.RerouteMessage(f.ctx, f.scope, source.Message.ID, input, key(change)); err != nil {
				t.Fatal(err)
			}
		}
		result, err := f.completeFixtureRoute(f.ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		route := result.Message.Route
		if change == "choose" {
			if route.Status != domain.MessageRouteResolved {
				t.Fatalf("未完成重新安排 %+v", route)
			}
			checkBudgetedDiscussionAudience(t, result, a.ID, c.ID)
		} else if route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 {
			t.Fatalf("成员失效时只唤醒了一人或擅自替补 %+v", route)
		}
	}
}
