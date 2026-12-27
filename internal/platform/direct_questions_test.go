package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

func waitingDirectQuestions(t *testing.T) (fixture, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
		case <-release:
		}
		return "核对完成"
	})
	return f, release
}

func directPromptForTest(t *testing.T, f fixture, chat domain.ID, req domain.RunRequest, in domain.NativeQuestion) (domain.NativePrompt, domain.Decision) {
	t.Helper()
	if req.OpenQuestion == nil || req.MCPToken != "" || req.MCPURL != "" {
		t.Fatal("原生提问能力或工具身份不符")
	}
	in.NativeSessionID = "native-" + string(req.SessionID)
	p, err := req.OpenQuestion(f.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.s.DirectDecisions(f.ctx, chat, domain.PageQuery{Limit: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("私聊未显示原题 %v", err)
	}
	d := page.Items[0]
	if d.DirectChatID != chat || d.SourceMessageID == "" || d.AuthorTurnID == "" || d.AuthorMemberID != "" || d.OwnerMemberID != "" ||
		d.ChannelID != "" || d.TaskID != "" || d.Status != domain.DecisionOpen || d.Relay != "direct_chat" || d.Kind != domain.GeneralDecision ||
		d.Question.Action != domain.NativeReply || d.Version != 1 || d.Question.Permission != in.Permission {
		t.Fatal("私聊题目身份错误")
	}
	raw, _ := json.Marshal(d)
	for _, hidden := range []string{in.Key, in.NativeSessionID, req.ClaimToken} {
		if strings.Contains(string(raw), hidden) {
			t.Fatal("题目泄漏运行标识")
		}
	}
	return p, d
}

func sourceForDirect(d domain.Decision) *domain.DirectAnswerSource {
	return &domain.DirectAnswerSource{DirectChatID: d.DirectChatID, MessageID: d.SourceMessageID}
}

func TestDirectQuestionsConcurrentInboxAndNativeReceipts(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	bot := f.documentBot(t, "林星")
	a := f.directChat(t, bot, "", "甲")
	b := f.directChat(t, bot, "", "乙")
	f.directSend(t, a.ID, "周报")
	ra := nextRun(t, f.p)
	f.directSend(t, b.ID, "月报")
	rb := nextRun(t, f.p)
	question := domain.NativeQuestion{Key: "same-native-key", Text: "确认导出范围"}
	if err := json.Unmarshal([]byte(exportQuestions), &question.Items); err != nil {
		t.Fatal(err)
	}
	pa, da := directPromptForTest(t, f, a.ID, ra, question)
	pb, db := directPromptForTest(t, f, b.ID, rb, domain.NativeQuestion{Key: question.Key, Text: "使用哪份报表？"})
	if da.ID == db.ID || da.BotID != bot || db.BotID != bot || da.AuthorName != "林星" || da.DirectChatTitle != "甲" || db.DirectChatTitle != "乙" {
		t.Fatal("同一助手跨聊天串题")
	}
	question.NativeSessionID = "native-" + string(ra.SessionID)
	if _, err := ra.OpenQuestion(f.ctx, question); !errors.Is(err, domain.Conflict) {
		t.Fatal("同轮重复原生请求未拒绝", err)
	}
	if _, err := rb.OpenQuestion(f.ctx, question); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("使用其他会话身份开题", err)
	}
	if _, err := pa.Claim(f.ctx); err == nil || pa.Record(f.ctx, domain.NativeReceived) == nil {
		t.Fatal("未答复时允许领取或确认")
	}
	if c, err := f.s.ReadDirectChat(f.ctx, a.ID, domain.DirectReadInput{ThroughMessageID: da.SourceMessageID}, key("read")); err != nil || c.Unread != 0 {
		t.Fatal("私聊读位没有推进", err)
	}
	api := libraryAPI(t, f)
	const inbox = "/api/v1/me/pending-decisions"
	path := "/api/v1/me/decisions/" + string(da.ID) + "/answer"
	history := "/api/v1/direct-chats/" + string(a.ID) + "/decisions"
	read := func(path string) []domain.Decision {
		t.Helper()
		rec := libraryRequest(t, api, http.MethodGet, path, "", "", nil)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("私聊题目未禁止缓存")
		}
		return libraryResponse[domain.Page[domain.Decision]](t, rec, 200).Items
	}
	if items := read(inbox); len(items) != 2 || items[0].ID != db.ID || items[1].ID != da.ID {
		t.Fatal("已读错误地改变待答状态")
	}
	for _, url := range []string{inbox, inbox + "?status=answered", history} {
		if res := libraryRequest(t, api, "GET", url, "", "member", nil); res.Code != 403 {
			t.Fatal("成员身份读取了私聊问题")
		}
	}
	in := domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(da)}
	if err := json.Unmarshal([]byte(exportAnswers), &in.Answers); err != nil {
		t.Fatal(err)
	}
	if res := libraryRequest(t, api, "POST", path, "answer", "member", in); res.Code != 403 {
		t.Fatal("成员身份可以代答")
	}
	bad := []domain.AnswerInput{
		{Version: 1, Text: "无来源"},
		{Version: 2, Text: "旧版", DirectSource: in.DirectSource},
		{Version: 1, Text: "错聊", DirectSource: sourceForDirect(db)},
		{Version: 1, Text: "错题", DirectSource: &domain.DirectAnswerSource{DirectChatID: a.ID, MessageID: db.SourceMessageID}},
		{Version: 1, Text: "混用", DirectSource: in.DirectSource, ChatSource: &domain.ChatAnswerSource{}},
		{Version: 1, Text: "混用", DirectSource: in.DirectSource, Answers: in.Answers},
		{Version: 1, Text: "混用", DirectSource: in.DirectSource, Permission: domain.AllowOnce},
		{Version: 1, Answers: in.Answers[:1], DirectSource: in.DirectSource},
	}
	for i, body := range bad {
		if res := libraryRequest(t, api, "POST", path, "answer", "", body); res.Code != 400 && res.Code != 412 {
			t.Fatalf("无效答复 %d 状态码 %d", i, res.Code)
		}
	}
	replies := make(chan *httptest.ResponseRecorder, 2)
	for _, k := range []string{"answer", "inbox"} {
		go func() { replies <- libraryRequest(t, api, "POST", path, k, "", in) }()
	}
	got := libraryResponse[domain.Decision](t, <-replies, 200)
	retry := libraryResponse[domain.Decision](t, <-replies, 200)
	if got.AnswerID == "" || got.AnswerMessageID == "" || got.AnswerID != retry.AnswerID || got.AnswerMessageID != retry.AnswerMessageID ||
		got.AnswerProgress != domain.AnswerSaved || got.NativeReplyState != "" || got.AnsweredAt == nil || got.AnswerText != "纳入周末样本吗？ 否\n导出格式 改用表格\n保留哪些列？ 名称，日期，日期用本地时间" {
		t.Fatal("重复提交生成不同回执、丢失答复或提前显示接收")
	}
	conflict := domain.AnswerInput{Version: 1, Text: "变更", DirectSource: in.DirectSource}
	if res := libraryRequest(t, api, "POST", path, "answer", "", conflict); res.Code != 409 {
		t.Fatalf("同键异载荷状态码 %d", res.Code)
	}
	if res := libraryRequest(t, api, "POST", path, "other", "", conflict); res.Code != 412 {
		t.Fatalf("异键改答状态码 %d", res.Code)
	}
	if items := read(inbox); len(items) != 1 || items[0].ID != db.ID {
		t.Fatal("作答甲影响了乙")
	}
	select {
	case <-pb.Ready:
		t.Fatal("甲的答复唤醒乙")
	default:
	}
	awaitNative(t, pa)
	type claim struct {
		answer domain.NativeAnswer
		err    error
	}
	claims := make(chan claim, 2)
	for range 2 {
		go func() { ans, err := pa.Claim(f.ctx); claims <- claim{ans, err} }()
	}
	first, second := <-claims, <-claims
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, domain.Conflict) || len(first.answer.Answers) != 3 ||
		first.answer.Answers[0].QuestionID != "weekend" || !slices.Equal(first.answer.Answers[2].OptionIDs, []domain.ID{"name", "date"}) {
		t.Fatal("原生领取次数或选项顺序错误", first.err, second.err)
	}
	check := func(progress domain.AnswerProgress) {
		t.Helper()
		for _, url := range []string{inbox + "?status=answered", history} {
			items := read(url)
			if len(items) != 1 || items[0].AnswerID != got.AnswerID || items[0].AnswerProgress != progress {
				t.Fatal("回执与原生证据不符", progress)
			}
		}
	}
	check(domain.AnswerSaved)
	if pa.Record(f.ctx, domain.NativeResumed) == nil || pa.Record(f.ctx, domain.NativeReceived) != nil || pa.Record(f.ctx, domain.NativeReceived) == nil {
		t.Fatal("原生接收顺序校验错误")
	}
	check(domain.AnswerReceived)
	if err := pa.Record(f.ctx, domain.NativeResumed); err != nil {
		t.Fatal(err)
	}
	check(domain.AnswerResumed)
	if d := libraryResponse[domain.Decision](t, libraryRequest(t, api, "POST", path, "answer", "", in), 200); d.AnswerProgress != domain.AnswerResumed {
		t.Fatal("幂等重试使回执倒退")
	}
	answer, err := f.s.AnswerDecision(f.ctx, db.ID, domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(db), Text: "  乙表  "}, key("answer"))
	if err != nil || answer.AnswerText != "乙表" {
		t.Fatal("私聊文本未保存", err)
	}
	awaitNative(t, pb)
	if ans, err := pb.Claim(f.ctx); err != nil || ans.Text != "乙表" || ans.Permission != "" {
		t.Fatal("乙未独立收到文本答复", err)
	}
	msgs, err := f.s.DirectHistory(f.ctx, a.ID, domain.HistoryQuery{})
	if err != nil || len(msgs.Items) != 3 || msgs.Items[0].ReplyToMessageID != da.SourceMessageID || msgs.Items[0].SourceKind != domain.SourceUser ||
		msgs.Items[0].ID != got.AnswerMessageID || msgs.Items[1].SourceKind != domain.SourceMember || msgs.Items[1].SenderID != bot {
		t.Fatal("答复未唯一写进原聊天", err)
	}
	f.directSend(t, a.ID, "下一条")
	select {
	case <-f.p.runs:
		t.Fatal("答复导致提前派发")
	default:
	}
	close(release)
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, "下一条") || strings.Contains(req.Prompt, "纳入周末样本") {
		t.Fatal("答复产生新轮或重发历史问答")
	}
	f.directState(t, a.ID, domain.RunSucceeded)
	f.directState(t, b.ID, domain.RunSucceeded)
	if pb.Record(f.ctx, domain.NativeReceived) == nil {
		t.Fatal("运行退出后仍能确认")
	}
	if items := read(inbox + "?status=answered"); len(items) != 2 || items[0].AnswerID != answer.AnswerID || items[0].AnswerProgress != domain.AnswerSaved {
		t.Fatal("运行成功被当作已接收")
	}
}

func TestDirectQuestionsPermissionIsLiveAndOneShot(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	chat := f.directChat(t, f.documentBot(t, "工具助手"), "", "权限确认")
	f.directSend(t, chat.ID, "核对文件")
	req := nextRun(t, f.p)
	api := libraryAPI(t, f)
	const operation = "测试助手 请求执行一次命令\n工作目录 /tmp\n命令 echo single-operation"
	for index, choice := range []domain.NativePermission{domain.DenyOnce, domain.AllowOnce} {
		q := domain.NativeQuestion{Key: "private-operation-" + string(choice), Text: operation, Permission: true}
		p, d := directPromptForTest(t, f, chat.ID, req, q)
		if d.Question.Facts != operation || d.Question.Text == operation || len(d.Question.Options) != 2 ||
			d.Question.Options[index].Effect != string(choice) {
			t.Fatal("单次权限详情或选项有误")
		}
		if page, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{}); err != nil || len(page.Items) != 1 || page.Items[0].Question.Facts != operation {
			t.Fatal("收件箱权限详情有误", err)
		}
		path := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
		for _, extra := range []map[string]any{
			{"option_index": index}, {"permission": "permanent"}, {"text": "允许"}, {"permission": choice, "permanent": true},
			{"permission": choice, "member_id": "other"}, {"permission": choice, "answers": []any{map[string]string{"question_id": "x"}}},
			{"permission": choice, "text": "允许"}, {"permission": choice, "chat_source": map[string]string{}},
			{"permission": choice, "answers": []any{}}, {"permission": choice, "text": ""}, {"permission": choice, "chat_source": nil},
		} {
			extra["direct_source"], extra["version"] = sourceForDirect(d), 1
			if code := libraryRequest(t, api, "POST", path, "bad", "", extra).Code; code != 400 {
				t.Fatalf("非单次授权未拒绝 %d", code)
			}
		}
		in := domain.AnswerInput{Version: d.Version, DirectSource: sourceForDirect(d), Permission: choice}
		saved := libraryResponse[domain.Decision](t, libraryRequest(t, api, "POST", path, "permission", "", in), 200)
		if saved.Question.Facts != "" || saved.AnswerOptionIndex == nil || *saved.AnswerOptionIndex != index || saved.AnswerText != d.Question.Options[index].Label {
			t.Fatal("单次权限答复内容有误或命令进入回执")
		}
		awaitNative(t, p)
		if got, err := p.Claim(f.ctx); err != nil || got.Permission != choice || got.Text != "" || len(got.Answers) != 0 {
			t.Fatal("单次权限结果错误", err)
		}
		p.Close()
		p.Close()
		if _, err := p.Claim(f.ctx); err == nil || p.Record(f.ctx, domain.NativeReceived) == nil {
			t.Fatal("已关闭的授权仍可领取或确认")
		}
	}
	close(release)
	f.directState(t, chat.ID, domain.RunSucceeded)
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM (
		SELECT question_json AS content FROM direct_questions UNION ALL SELECT content FROM direct_messages
		UNION ALL SELECT result_json FROM idempotency_keys UNION ALL SELECT payload_json FROM audit_events
	) WHERE instr(content,?)>0`, "single-operation").Scan(&count); err != nil || count != 0 {
		t.Fatal("命令详情写入持久记录", err)
	}
}

func TestDirectQuestionsExpireRevokeAndRotate(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if strings.Contains(req.Prompt, "触发提问") {
			select {
			case <-ctx.Done():
			case <-release:
			}
		}
		return "完成"
	})
	bot := f.documentBot(t, "可撤权助手")
	chat := f.directChat(t, bot, "", "切换前")
	f.directSend(t, chat.ID, "建立会话")
	first := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	tools := []domain.ToolName{domain.ToolProposeTaskDecision}
	update := func(name string) {
		t.Helper()
		if _, err := f.s.SaveBot(f.ctx, bot, domain.BotInput{Name: "可撤权助手", Role: name, ProviderID: "test", Tools: tools}, key(name)); err != nil {
			t.Fatal(err)
		}
	}
	update("更换角色")
	f.directSend(t, chat.ID, "触发提问")
	req := nextRun(t, f.p)
	if first.SessionID == req.SessionID || req.NativeSessionID != "" {
		t.Fatal("设置变化后没有轮换会话")
	}
	const prompt = "按周还是按月？"
	input := domain.NativeQuestion{Key: "same-call", NativeSessionID: "native-" + string(first.SessionID), Text: prompt}
	for _, opener := range []domain.OpenQuestion{first.OpenQuestion, req.OpenQuestion} {
		if _, err := opener(f.ctx, input); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatal("旧会话仍能提问", err)
		}
	}
	input.NativeSessionID = "native-" + string(req.SessionID)
	for _, invalid := range []string{req.ClaimToken, input.NativeSessionID, input.Key, string(req.SessionID)} {
		input.Text = prompt + invalid
		if _, err := req.OpenQuestion(f.ctx, input); !errors.Is(err, domain.Invalid) {
			t.Fatal("允许把私有运行身份写进原题")
		}
	}
	input.Text = prompt
	expiry := time.Now().Add(time.Second)
	input.ExpiresAt = &expiry
	expired, d := directPromptForTest(t, f, chat.ID, req, input)
	awaitNative(t, expired)
	if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Text: "周", DirectSource: sourceForDirect(d)}, key("late")); err == nil {
		t.Fatal("过期后仍可答复")
	}
	if _, err := expired.Claim(f.ctx); err == nil {
		t.Fatal("过期后仍可领取")
	}
	p, d := directPromptForTest(t, f, chat.ID, req, domain.NativeQuestion{Key: "new-call", Text: prompt})
	saved, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, Text: "按周", DirectSource: sourceForDirect(d)}, key("current"))
	if err != nil || saved.AnswerProgress != domain.AnswerSaved {
		t.Fatal("轮换后的原生会话不能作答", err)
	}
	awaitNative(t, p)
	pending, other := directPromptForTest(t, f, chat.ID, req, domain.NativeQuestion{Key: "pending", Text: "保留日期吗？"})
	tools = []domain.ToolName{domain.ToolSendMessage}
	update("移除提问")
	awaitNative(t, pending)
	if _, err := p.Claim(f.ctx); err == nil {
		t.Fatal("授权已变更仍可领取旧答案")
	}
	if _, err := f.s.AnswerDecision(f.ctx, other.ID, domain.AnswerInput{Version: 1, Text: "是", DirectSource: sourceForDirect(other)}, key("revoked")); err == nil {
		t.Fatal("撤权后仍可作答")
	}
	if page, err := f.s.DirectDecisions(f.ctx, chat.ID, domain.PageQuery{}); err != nil || len(page.Items) != 3 ||
		page.Items[0].Status != domain.DecisionWithdrawn || page.Items[1].AnswerProgress != domain.AnswerSaved || page.Items[2].Status != domain.DecisionWithdrawn {
		t.Fatal("撤回改变了已答回执或丢失历史", err)
	}
	close(release)
	f.directState(t, chat.ID, domain.RunSucceeded)
	f.directSend(t, chat.ID, "已撤权")
	if denied := nextRun(t, f.p); denied.OpenQuestion != nil || denied.MCPToken != "" {
		t.Fatal("显式工具列表未授予提问权限却可以提问")
	}
	f.directState(t, chat.ID, domain.RunSucceeded)
}

func TestDirectQuestionsRestartAndRetiredHistory(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "核对项目", CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, f.documentBot(t, "历史助手"), project.ID, "核对历史")
	f.directSend(t, chat.ID, "核对日期")
	req := nextRun(t, f.p)
	p, d := directPromptForTest(t, f, chat.ID, req, domain.NativeQuestion{Key: "accepted", Text: "使用哪一天？"})
	pending, other := directPromptForTest(t, f, chat.ID, req, domain.NativeQuestion{Key: "unanswered", Text: "使用哪个时区？"})
	input := domain.AnswerInput{Version: d.Version, DirectSource: sourceForDirect(d), Text: "星期六"}
	saved, err := f.s.AnswerDecision(f.ctx, d.ID, input, key("answer"))
	if err != nil {
		t.Fatal(err)
	}
	awaitNative(t, p)
	if _, err := p.Claim(f.ctx); err != nil {
		t.Fatal(err)
	}
	close(release)
	f.directState(t, chat.ID, domain.RunSucceeded)
	awaitNative(t, pending)
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	restoreOrphan := func() {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("UPDATE direct_questions SET status='open',withdrawn_at=NULL WHERE id=?", other.ID); err != nil {
			t.Fatal(err)
		}
	}
	restoreOrphan()
	f.db, err = store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.db.Close(); err != nil {
			t.Error(err)
		}
	})
	f = restartDirectFixture(t, f)
	check := func(retired bool) {
		t.Helper()
		history, err := f.s.DirectDecisions(f.ctx, chat.ID, domain.PageQuery{Limit: 1})
		if err != nil || len(history.Items) != 1 || history.Items[0].ID != other.ID || history.Items[0].Status != domain.DecisionWithdrawn ||
			history.Items[0].WithdrawnAt == nil || history.NextCursor == "" {
			t.Fatal("未答问题没有撤回或分页丢失", err)
		}
		history, err = f.s.DirectDecisions(f.ctx, chat.ID, domain.PageQuery{Limit: 1, Before: history.NextCursor})
		if err != nil || len(history.Items) != 1 || history.Items[0].AnswerID != saved.AnswerID || history.Items[0].AnswerProgress != domain.AnswerSaved ||
			history.Items[0].NativeReplyState != domain.NativeSending || history.Items[0].ProjectName != project.Name || (history.Items[0].ProjectID == "") != retired {
			t.Fatal("重启或删除项目改变历史答复", err)
		}
		page, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{})
		if err != nil || len(page.Items) != 0 {
			t.Fatal("历史问题重新激活", err)
		}
		if _, err := p.Claim(f.ctx); err == nil || p.Record(f.ctx, domain.NativeReceived) == nil {
			t.Fatal("旧运行重新认领或确认")
		}
		if _, err := f.s.AnswerDecision(f.ctx, other.ID, domain.AnswerInput{Version: 1, Text: "北京时间", DirectSource: sourceForDirect(other)}, key("stale")); err == nil {
			t.Fatal("未答问题重新变成可答")
		}
		select {
		case <-f.p.runs:
			t.Fatal("历史答复被投递给新运行")
		default:
		}
	}
	check(false)
	if replay, err := f.s.AnswerDecision(f.ctx, d.ID, input, key("answer")); err != nil || replay.AnswerID != saved.AnswerID {
		t.Fatal("可读会话丢失重试回执", err)
	}
	channel := domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	if _, err := f.s.DeleteScope(f.ctx, channel, domain.ScopeDeleteInput{ConfirmName: "日常"}, key("channel")); err != nil {
		t.Fatal(err)
	}
	check(false)
	restoreOrphan()
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: project.ID}, domain.ScopeDeleteInput{ConfirmName: project.Name}, key("delete")); err != nil {
		t.Fatal(err)
	}
	check(true)
	for _, k := range []string{"answer", "retry"} {
		if _, err := f.s.AnswerDecision(f.ctx, d.ID, input, key(k)); !errors.Is(err, domain.Forbidden) {
			t.Fatal("只读历史仍允许重放答复", err)
		}
	}
}

func TestDirectQuestionsFollowAccountAndBudget(t *testing.T) {
	for _, kind := range []string{"account", "budget"} {
		t.Run(kind, func(t *testing.T) {
			f, release := waitingDirectQuestions(t)
			c := f.directChat(t, f.documentBot(t, "账单助手"), "", "预算")
			cfg := budgetConfig()
			budget, err := f.s.SaveBudgets(f.ctx, cfg, key("initial-budget"))
			if err != nil {
				t.Fatal(err)
			}
			account, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "test", Label: "测试账号"}, key("account"))
			if err != nil {
				t.Fatal(err)
			}
			yes := true
			account, err = f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: account.Revision, Default: &yes}, key("default"))
			if err != nil {
				t.Fatal(err)
			}
			f.directSend(t, c.ID, "核对账单")
			req := nextRun(t, f.p)
			if req.AccountID != account.ID || req.AccountRevision != account.AuthRevision || req.Boundary == nil ||
				len(req.Boundary.WritableRoots) != 1 || req.AccountHome == "" || req.Boundary.WritableRoots[0] != req.AccountHome {
				t.Fatal("原生提问未沿用账号和沙箱")
			}
			p, d := directPromptForTest(t, f, c.ID, req, domain.NativeQuestion{Key: "bill", Text: "是否核对？"})
			if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(d), Text: "核对"}, key("answer")); err != nil {
				t.Fatal(err)
			}
			awaitNative(t, p)
			if report, err := f.s.Budgets(f.ctx); err != nil || len(report.Limits) != 1 || report.Limits[0].ReservedUSD != .2 {
				t.Fatal("作答改变原预留预算", err)
			}
			pending, _ := directPromptForTest(t, f, c.ID, req, domain.NativeQuestion{Key: "still-open", Text: "按月汇总吗？"})
			if kind == "account" {
				_, err = f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: account.Revision, Reauth: true}, key("reauth"))
			} else {
				cfg.Revision = budget.Revision
				cfg.Limits[0].LimitUSD = .5
				_, err = f.s.SaveBudgets(f.ctx, cfg, key("replacement"))
			}
			if err != nil {
				t.Fatal(err)
			}
			awaitNative(t, pending)
			if _, err := p.Claim(f.ctx); err == nil {
				t.Fatal("原账号或预算已变更仍可领取")
			}
			close(release)
			f.directState(t, c.ID, domain.RunSucceeded)
			if usage, err := f.s.Usage(f.ctx, domain.UsageQuery{AccountID: account.ID}); err != nil || len(usage.Items) != 1 ||
				usage.Items[0].DirectChatID != c.ID || usage.Totals.Input != 100 || usage.Totals.Output != 20 {
				t.Fatal("答复改变用量或账号归属", err)
			}
		})
	}
}

func TestDirectQuestionsRejectChangedRunAndReceipt(t *testing.T) {
	for _, field := range []string{"generation", "claim", "session", "native", "process", "exit", "answer"} {
		t.Run(field, func(t *testing.T) {
			f, release := waitingDirectQuestions(t)
			c := f.directChat(t, f.documentBot(t, "原轮核验"), "", "只交原轮")
			f.directSend(t, c.ID, "核对")
			req := nextRun(t, f.p)
			ask := func(k string) (domain.NativePrompt, domain.Decision) {
				t.Helper()
				p, d := directPromptForTest(t, f, c.ID, req, domain.NativeQuestion{Key: "call-" + k, Text: "是否归档？"})
				if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(d), Text: "需要"}, key(k)); err != nil {
					t.Fatal(err)
				}
				awaitNative(t, p)
				return p, d
			}
			claimed, d := ask("claimed")
			if _, err := claimed.Claim(f.ctx); err != nil {
				t.Fatal(err)
			}
			unclaimed, other := ask("saved")
			var prior domain.DirectTurn
			var err error
			if field == "answer" {
				var db *sql.DB
				db, err = sql.Open("sqlite", "file:"+f.databasePath+"?mode=rw")
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				_, err = db.Exec("UPDATE direct_questions SET answer_id='other-'||answer_id WHERE id IN (?,?)", d.ID, other.ID)
			} else {
				err = f.db.Update(f.ctx, func(tx domain.Transaction) error {
					turn, err := tx.DirectTurn(d.AuthorTurnID)
					if err != nil {
						return err
					}
					prior = turn
					switch field {
					case "generation":
						turn.Generation++
					case "claim":
						turn.ClaimToken = "changed"
					case "session":
						turn.SessionID = "replacement"
					case "native":
						turn.AcceptedNativeID = "replacement"
					case "process":
						turn.Process.StartedAt = "replacement"
					case "exit":
						at := time.Now().UTC()
						turn.ProcessExitedAt = &at
					}
					return tx.UpdateDirectTurn(turn, prior.ClaimToken)
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := unclaimed.Claim(f.ctx); err == nil || claimed.Record(f.ctx, domain.NativeReceived) == nil {
				t.Fatal("运行或回执变更后仍能领取或确认")
			}
			claimed.Close()
			unclaimed.Close()
			if prior.ID != "" {
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					changed, err := tx.DirectTurn(prior.ID)
					if err != nil {
						return err
					}
					return tx.UpdateDirectTurn(prior, changed.ClaimToken)
				}); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
		})
	}
}

func TestDirectQuestionsExpiryStopsClaimButKeepsVerifiedReceipts(t *testing.T) {
	f, release := waitingDirectQuestions(t)
	bot := f.documentBot(t, "期限核验")
	c := f.directChat(t, bot, "", "领取时间")
	f.directSend(t, c.ID, "核对")
	req := nextRun(t, f.p)
	deadline := time.Now().Add(4 * time.Second)
	save := func(k string, claim bool) domain.NativePrompt {
		t.Helper()
		p, d := directPromptForTest(t, f, c.ID, req, domain.NativeQuestion{Key: "native-" + k, Text: "是否保留日期？", ExpiresAt: &deadline})
		if _, err := f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: 1, DirectSource: sourceForDirect(d), Text: "保留"}, key(k)); err != nil {
			t.Fatal(err)
		}
		awaitNative(t, p)
		if claim {
			if _, err := p.Claim(f.ctx); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	claimed := save("claimed", true)
	changed := save("revoked", true)
	pending := save("pending", false)
	<-time.After(time.Until(deadline))
	if _, err := pending.Claim(f.ctx); err == nil {
		t.Fatal("到期后首次领取成功")
	}
	if err := claimed.Record(f.ctx, domain.NativeReceived); err != nil {
		t.Fatal("到期前已领取却丢失接收凭据", err)
	}
	if err := claimed.Record(f.ctx, domain.NativeResumed); err != nil {
		t.Fatal("到期前已领取却丢失工作恢复凭据", err)
	}
	if _, err := claimed.Claim(f.ctx); err == nil {
		t.Fatal("到期后重复领取成功")
	}
	if _, err := f.s.SaveBot(f.ctx, bot, domain.BotInput{Name: "期限核验", Role: "变更", ProviderID: "test", Tools: []domain.ToolName{domain.ToolSendMessage}}, key("revoke")); err != nil {
		t.Fatal(err)
	}
	if changed.Record(f.ctx, domain.NativeReceived) == nil {
		t.Fatal("撤权后接受了过期运行的回执")
	}
	close(release)
	f.directState(t, c.ID, domain.RunSucceeded)
}
