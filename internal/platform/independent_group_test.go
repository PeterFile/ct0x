package platform_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestIndependentGroupRepliesQuoteOriginal(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "设计", domain.Permanent)
	b := f.member(t, "客户端", domain.Permanent)
	c := f.member(t, "服务端", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	budgetedDiscussionChannel(t, f, 1)
	ready := budgetedDiscussionProvider(f)
	in := domain.MessageInput{Content: "你们分别说说自己的看法"}
	source := f.message(t, in, key("opinions")).Message
	f.member(t, "后来者", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	routed := routeMessage(t, f, source.ID, domain.MessageRouteResolved)
	checkBudgetedDiscussionAudience(t, domain.MessageResult{Message: routed}, a.ID, b.ID, c.ID)
	views := map[domain.ID]string{a.ID: "建议减少层级。", b.ID: "加载要快。", c.ID: "我倾向保留接口。"}
	for range views {
		select {
		case run := <-ready:
			view := views[run.id.MemberID]
			if view == "" || !strings.Contains(run.request.Prompt, in.Content) {
				t.Fatal("独立请求重复、误投或丢失原话")
			}
			target := a.ID
			if run.id.MemberID == a.ID {
				target = b.ID
			}
			if _, err := budgetedDiscussionPost(f, run.id, "relay", "再听听其他人的看法", target); err == nil {
				t.Fatal("独立答复不能发起接力")
			}
			run.finish <- view
			views[run.id.MemberID] = ""
			record := waitForContextRun(t, f, f.scope, run.id.MemberID, source.ID)
			if record.Reply == nil || record.Reply.SenderID != run.id.MemberID || record.Reply.Content != view ||
				record.Reply.ReplyToMessageID != source.ID || record.Reply.QuoteExcerpt != in.Content {
				t.Fatalf("没有由本人引用用户原话答复 %+v", record.Reply)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("未收到全部独立运行")
		}
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 4 {
		t.Fatalf("期望只有原话和三条独立答复 %+v %v", history, err)
	}
}

func TestIndependentGroupRouting(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "组长", domain.Permanent)
	b := f.member(t, "设计", domain.Permanent)
	c := f.member(t, "编辑", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	budgetedDiscussionChannel(t, f, 1)
	check := func(text string, targets []domain.ID, want ...domain.ID) {
		t.Helper()
		got, err := f.completeFixtureRoute(f.ctx, f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: targets}, key(text)))
		if err != nil {
			t.Fatal(err)
		}
		checkBudgetedDiscussionAudience(t, got, want...)
	}
	for _, text := range []string{"请大家各自分析一处风险", "你们分别修改自己负责的模块", "各位，每人分享一个想法", "你们在目录里各自新建一个样例"} {
		check(text, nil, a.ID, b.ID, c.ID)
	}
	check("你们分别给出理由", []domain.ID{b.ID, c.ID}, b.ID, c.ID)
	check("请分别核对样本", []domain.ID{a.ID, b.ID, c.ID}, a.ID, b.ID, c.ID)
	check("大家分别写下建议", []domain.ID{b.ID}, b.ID)
	check("编辑，你觉得这段文字可以怎么优化？", nil, c.ID)
	for _, text := range []string{
		"你们讨论下修改方案", "大家分别讨论一下方案", "你们私下讨论一下，只告诉我结论", "你们先讨论方案，不要修改文件",
		"大家分别修改草稿，等我确认后再执行", "你们分别更新各自的文件，等我批准后再改", "大家分别修复各自的问题，先不要动手",
		"大家不要分别写", "你们各自完成了哪些工作", "你们分别写过什么", "你们分别修改过的文件", "你们分别修改了吗？",
		"如果大家各自更新内容，我怎么确认", "上次说大家分别给出建议", "“你们分别给出建议”是旧要求", "请分别介绍产品和市场",
	} {
		check(text, nil, a.ID)
	}
}

func TestIndependentGroupDoesNotSilentlyDropMembers(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "组长", domain.Permanent)
	setChatDefault(t, f, a.ID, "lead")
	b := f.member(t, "设计", domain.Permanent)
	c := f.member(t, "编辑", domain.Permanent)
	sent := f.message(t, domain.MessageInput{Content: "大家各自给一个建议"}, key("group"))
	if _, err := f.s.LeaveMember(f.ctx, f.scope, b.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	f.member(t, "新成员", domain.Permanent)
	for _, action := range []string{"first", "retry", "select"} {
		if action != "first" {
			in := domain.RerouteMessageInput{}
			if action == "select" {
				in.RecipientMemberIDs = []domain.ID{a.ID, c.ID}
			}
			if _, err := f.s.RerouteMessage(f.ctx, f.scope, sent.Message.ID, in, key(action)); err != nil {
				t.Fatal(err)
			}
		}
		got, err := f.completeFixtureRoute(f.ctx, sent)
		if err != nil {
			t.Fatal(err)
		}
		if action == "select" {
			checkBudgetedDiscussionAudience(t, got, a.ID, c.ID)
		} else if route := got.Message.Route; route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 {
			t.Fatalf("有成员失效却部分投递或自动换人 %+v", route)
		}
	}
	for i := range 6 {
		f.member(t, fmt.Sprintf("同事%d", i), domain.Permanent)
	}
	got, err := f.completeFixtureRoute(f.ctx, f.message(t, domain.MessageInput{Content: "大家分别评估方案"}, key("large")))
	if err != nil {
		t.Fatal(err)
	}
	if route := got.Message.Route; route.Status != domain.MessageRouteUnavailable || len(route.RecipientMemberIDs) != 0 || !strings.Contains(route.Detail, "@") {
		t.Fatalf("剩余轮数不够时应请用户选人 %+v", route)
	}
}
