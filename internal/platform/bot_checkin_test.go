package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func checkinsFor(t *testing.T, f fixture, bot domain.ID, kinds ...string) domain.BotCheckins {
	t.Helper()
	value, err := f.s.BotCheckins(f.ctx, bot)
	if err != nil || value.BotID != bot || len(value.Items) != len(kinds) {
		t.Fatalf("主 Bot 跟进应为 %v，实际 %+v，错误 %v", kinds, value, err)
	}
	for i, kind := range kinds {
		item := value.Items[i]
		if item.Kind != kind || item.ID == "" || item.At.IsZero() || item.Version < 1 {
			t.Fatalf("跟进记录不符 %+v", item)
		}
	}
	return value
}

func ageCheckinQuestion(t *testing.T, f fixture, d domain.Decision, age time.Duration) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := "UPDATE decisions SET created_at=? WHERE id=?"
	if d.DirectChatID != "" {
		query = "UPDATE direct_questions SET created_at=? WHERE id=?"
	}
	result, err := db.Exec(query, d.CreatedAt.Add(-age).UTC().Format("2006-01-02T15:04:05.000000000Z"), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatal("未找到唯一的原问题", err)
	}
}

func TestBotCheckinWelcomeFollowsPrimary(t *testing.T) {
	f := newFixture(t)
	first, second := f.documentBot(t, "小满"), f.documentBot(t, "立春")
	api := libraryAPI(t, f)
	path := func(id domain.ID) string { return "/api/v1/bots/" + string(id) + "/check-ins" }
	response := libraryRequest(t, api, "GET", path(first), "", "", nil)
	initial := libraryResponse[domain.BotCheckins](t, response, 200)
	if len(initial.Items) != 1 || initial.Items[0].Kind != "welcome" || initial.NextMS != 0 || initial.BotID != first {
		t.Fatal("缺少首次问候", initial)
	}
	welcome := initial.Items[0].BotCheckinKey
	if r := libraryRequest(t, api, "PUT", path(first)+"/dismiss", "foreign", "agent", welcome); r.Code != 403 {
		t.Fatal("其他身份可忽略主 Bot 问候", r.Code)
	}
	if _, err := f.s.SetPrimaryBot(f.ctx, second, key("second")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.BotCheckins(f.ctx, first); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("原主 Bot 还能读取问候", err)
	}
	if _, err := f.s.DismissBotCheckin(f.ctx, first, welcome, key("old")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("旧页面可关闭新主 Bot 问候", err)
	}
	if checkinsFor(t, f, second, "welcome").Items[0].BotCheckinKey != welcome {
		t.Fatal("切换主 Bot 后创建了另一份问候")
	}
	for range 2 {
		r := libraryRequest(t, api, "PUT", path(second)+"/dismiss", "dismiss", "", welcome)
		if libraryResponse[domain.BotCheckinKey](t, r, 200) != welcome {
			t.Fatal("重复请求未返回原回执")
		}
	}
	if _, err := f.s.SetPrimaryBot(f.ctx, first, key("restore")); err != nil {
		t.Fatal(err)
	}
	checkinsFor(t, f, first)
	conversations, err := f.s.Conversations(f.ctx)
	if err != nil || len(conversations.Bots) != 2 || conversations.Bots[0].PrimaryChatID != "" || conversations.Bots[1].PrimaryChatID != "" || len(f.p.runs) != 0 {
		t.Fatal("问候创建了会话或执行", err)
	}
}

func TestBotCheckinOriginalQuestionVersion(t *testing.T) {
	f := newFixture(t)
	bot := f.documentBot(t, "协作")
	identity := startConsoleRun(t, f)
	d := consoleQuestion(t, f, identity, "", "只统计工作日", "first")
	before := checkinsFor(t, f, bot, "welcome")
	if before.NextMS <= 0 || before.NextMS > (15*time.Minute).Milliseconds() {
		t.Fatal("待答事项没有下次跟进时间")
	}
	early := domain.BotCheckinKey{ID: d.ID, Version: d.Version, Kind: "channel"}
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, early, key("early")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("提前忽略了尚未发出的提醒", err)
	}
	ageCheckinQuestion(t, f, d, 16*time.Minute)
	if item := checkinsFor(t, f, bot, "welcome", "channel").Items[1]; item.BotCheckinKey != early || !item.At.Equal(d.CreatedAt.Add(-time.Minute)) {
		t.Fatalf("跟进时间或原问题绑定错误 %+v", item)
	}
	revised := consoleQuestion(t, f, identity, "", "另有周末样本", "revised")
	if revised.ID != d.ID || revised.Version <= d.Version {
		t.Fatal("未更新原问题")
	}
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, early, key("old")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("旧版本可忽略新问题", err)
	}
	item := checkinsFor(t, f, bot, "welcome", "channel").Items[1]
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, item.BotCheckinKey, key("ignore")); err != nil {
		t.Fatal(err)
	}
	third := consoleQuestion(t, f, identity, "", "周末有两份样本", "third")
	checkinsFor(t, f, bot, "welcome")
	page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != d.ID || page.Items[0].Version != third.Version || third.Version <= revised.Version {
		t.Fatal("忽略提醒更改了问题或无法继续更新", err)
	}
}

func TestBotCheckinDirectPrivacyAndRevocation(t *testing.T) {
	f, _ := waitingDirectQuestions(t)
	main, peer := f.documentBot(t, "小满"), f.documentBot(t, "清和")
	a, b := f.directChat(t, peer, "", "春季私事"), f.directChat(t, peer, "", "夏季私事")
	f.directSend(t, a.ID, "整理书单")
	expires := time.Now().Add(10 * time.Minute)
	pa, da := directPromptForTest(t, f, a.ID, nextRun(t, f.p), domain.NativeQuestion{Key: "private-a", Text: "书单按月份吗", ExpiresAt: &expires})
	defer pa.Close()
	f.directSend(t, b.ID, "整理相册")
	pb, db := directPromptForTest(t, f, b.ID, nextRun(t, f.p), domain.NativeQuestion{Key: "private-b", Text: "照片怎么排"})
	defer pb.Close()
	ageCheckinQuestion(t, f, da, 12*time.Minute)
	ageCheckinQuestion(t, f, db, 16*time.Minute)
	current := checkinsFor(t, f, main, "welcome", "direct", "direct")
	if current.Items[1].ID != da.ID || current.Items[2].ID != db.ID || current.NextMS <= 0 || current.NextMS > (10*time.Minute).Milliseconds() {
		t.Fatal("临近到期提醒或同时跟进不符", current)
	}
	body, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"清和", "私事", "书单", "照片", "private-", string(a.ID), string(b.ID), string(peer), string(db.AuthorTurnID), string(da.SourceMessageID)} {
		if strings.Contains(string(body), hidden) {
			t.Fatal("提醒带入另一段私聊的内容或执行身份")
		}
	}
	if _, err := f.s.AnswerDecision(f.ctx, da.ID, domain.AnswerInput{Version: da.Version, DirectSource: sourceForDirect(da), Text: "按月"}, key("answer")); err != nil {
		t.Fatal(err)
	}
	if item := checkinsFor(t, f, main, "welcome", "direct").Items[1]; item.ID != db.ID {
		t.Fatal("已答但尚未领取的问题被再次跟进")
	}
	if _, err := f.s.SaveBot(f.ctx, peer, domain.BotInput{Name: "清和", Role: "变更访问", ProviderID: "test"}, key("revoke")); err != nil {
		t.Fatal(err)
	}
	checkinsFor(t, f, main, "welcome")
	if _, err := f.s.DismissBotCheckin(f.ctx, main, current.Items[2].BotCheckinKey, key("stale")); !errors.Is(err, domain.PreconditionFailed) || len(f.p.runs) != 0 {
		t.Fatal("撤权后仍能操作或触发执行", err)
	}
}

func TestBotCheckinsBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_CHECKINS_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_CHECKINS_E2E=1 验证主 Bot 主动跟进")
	}
	f, _ := waitingDirectQuestions(t)
	main, peer := f.documentBot(t, "小满"), f.documentBot(t, "清和")
	primary, err := f.s.OpenPrimaryChat(f.ctx, main, key("primary"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, peer, "", "月度书单")
	f.directSend(t, chat.ID, "整理书单")
	prompt, d := directPromptForTest(t, f, chat.ID, nextRun(t, f.p), domain.NativeQuestion{Key: "book-list", Text: "书单按月份还是作者排序？"})
	defer prompt.Close()
	ageCheckinQuestion(t, f, d, 16*time.Minute)
	if got := checkinsFor(t, f, main, "welcome", "direct"); got.ChatID != primary.ID {
		t.Fatal("未绑定普通主会话")
	}
	runChatBrowser(t, f.s, os.Getenv("AW_BOT_CHECKINS_EVIDENCE"), "bot-checkins")
	checkinsFor(t, f, main)
	page, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != d.ID {
		t.Fatal("查看或忽略提醒改变了待答问题", err)
	}
	history, err := f.s.DirectHistory(f.ctx, primary.ID, domain.HistoryQuery{})
	if err != nil || len(history.Items) != 0 || len(f.p.runs) != 0 {
		t.Fatal("提醒进入了聊天历史或额外发起执行", err)
	}
}

func TestBotCheckinReassignedReporter(t *testing.T) {
	f, original, next := sharedGapRuns(t)
	bot := f.documentBot(t, "协作")
	first := reportSharedGap(t, f, original, "只统计工作日", "first")
	reportSharedGap(t, f, next, "只统计工作日", "second")
	ageCheckinQuestion(t, f.fixture, first, 16*time.Minute)
	before := checkinsFor(t, f.fixture, bot, "welcome", "channel").Items[1]
	close(next.release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, next.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	leaveGapReporter(t, f, original)
	after := checkinsFor(t, f.fixture, bot, "welcome", "channel").Items[1]
	if before.ID != first.ID || after.ID != first.ID || after.Version != first.Version+1 || !before.At.Equal(after.At) {
		t.Fatal("换人后未保留原问题和新版归属")
	}
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, before.BotCheckinKey, key("stale-owner")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("旧负责人版本仍可忽略", err)
	}
	leaveGapReporter(t, f, next)
	checkinsFor(t, f.fixture, bot, "welcome")
}

func chooseOwnerCheckin(t *testing.T) (fixture, domain.ID, domain.Decision) {
	t.Helper()
	f, _ := routedFixture(t, testMessageRouter(func(context.Context, routeproposal.Request) (routeproposal.Proposal, error) {
		return routeproposal.Proposal{Intent: routeproposal.NewWork, GoalSummary: "撰写核对记录"}, nil
	}))
	bot := f.documentBot(t, "小满")
	f.member(t, "调查", domain.Permanent)
	f.member(t, "核对", domain.Permanent)
	result := f.routedMessage(t, domain.MessageInput{Content: "请写一份项目核对记录。"}, key("choose"), fixtureRouteSpec{})
	d := result.Decision
	if d == nil || d.AuthorMemberID != domain.LocalUser || d.Question.Action != domain.ChooseOwner {
		t.Fatal("预期用户原消息等待选择负责人")
	}
	return f, bot, *d
}

func TestBotCheckinTimerWithdrawal(t *testing.T) {
	f, bot, d := chooseOwnerCheckin(t)
	if checkinsFor(t, f, bot, "welcome").NextMS <= 0 {
		t.Fatal("尚未到期的问题未安排跟进")
	}
	if _, err := f.s.SavePolicy(f.ctx, d.Scope, domain.PolicyInput{}, key("change")); err != nil {
		t.Fatal(err)
	}
	if checkinsFor(t, f, bot, "welcome").NextMS != 0 {
		t.Fatal("问题失效后未取消尚未到期的跟进")
	}
}

func TestBotCheckinChooseOwner(t *testing.T) {
	f, bot, d := chooseOwnerCheckin(t)
	ageCheckinQuestion(t, f, d, 16*time.Minute)
	f = restartDirectFixture(t, f)
	if item := checkinsFor(t, f, bot, "welcome", "channel").Items[1]; item.ID != d.ID {
		t.Fatal("错过应由用户指定负责人的事项")
	}
	original := domain.BotCheckinKey{ID: d.ID, Version: d.Version, Kind: "channel"}
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, original, key("dismiss-before-delete")); err != nil {
		t.Fatal(err)
	}
	checkinsFor(t, f, bot, "welcome")
	if _, err := f.s.DeleteScope(f.ctx, d.Scope, domain.ScopeDeleteInput{ConfirmName: "路由"}, key("delete")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DismissBotCheckin(f.ctx, bot, original, key("dismiss-before-delete")); !errors.Is(err, domain.NotFound) {
		t.Fatal("永久删除频道后仍可读取原忽略回执", err)
	}
}

func TestBotCheckinPreservesUnverifiedChat(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	driver := f.executor.(*directTestDriver)
	driver.finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.BoundaryEnforcement = domain.BoundaryUnavailable
		return nil
	}
	bot := f.documentBot(t, "小满")
	chat, err := f.s.OpenPrimaryChat(f.ctx, bot, key("main"))
	if err != nil {
		t.Fatal(err)
	}
	if got := checkinsFor(t, f, bot, "welcome"); got.ChatID != chat.ID {
		t.Fatal("主会话没有显示首次问候")
	}
	f.directSend(t, chat.ID, "请核对我的文稿")
	original := nextRun(t, f.p)
	if strings.Contains(original.Prompt, "welcome") || strings.Contains(original.Prompt, "check-ins") {
		t.Fatal("平台提醒出现在模型输入")
	}
	close(release)
	f.directState(t, chat.ID, domain.RunUnknown)
	if got := checkinsFor(t, f, bot, "welcome"); got.ChatID != "" || len(f.p.runs) != 0 {
		t.Fatal("未核对会话被用于跟进或自动启动了下一轮")
	}
	chats, err := f.s.Conversations(f.ctx)
	if err != nil || len(chats.Bots) != 1 || chats.Bots[0].PrimaryChatID != chat.ID {
		t.Fatal("主会话绑定被替换", err)
	}
}
