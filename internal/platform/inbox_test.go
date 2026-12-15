package platform_test

import (
	"net/http"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

const inboxPath = "/api/v1/me/inbox"

func TestInboxReadSnapshotSurvivesRetryAndRestart(t *testing.T) {
	f := newFixture(t)
	identity := startConsoleRun(t, f)
	source := consoleQuestion(t, f, identity, "", "已核对工作日", "inbox question")
	api := libraryAPI(t, f)
	get := func() domain.InboxChannel {
		t.Helper()
		list := libraryResponse[[]domain.InboxChannel](t, libraryRequest(t, api, http.MethodGet, inboxPath, "", "", nil), http.StatusOK)
		if len(list) != 1 || list[0].Scope != f.scope || list[0].Unread != 1 || list[0].Mentions != 0 {
			t.Fatalf("未读频道错误 %+v", list)
		}
		return list[0]
	}
	before := get()
	if before.ThroughMessageID != source.SourceMessageID {
		t.Fatalf("未读边界不在原消息 %+v", before)
	}
	out, err := f.s.CallMemberTool(f.ctx, identity, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key("inbox reply").PayloadSHA256,
		Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "inbox reply"}, Content: "@user 这条是普通消息"}})
	if err != nil {
		t.Fatal(err)
	}
	later := out.(domain.MessageResult).Message
	preview := func(query string) domain.Page[domain.InboxMessage] {
		t.Helper()
		return libraryResponse[domain.Page[domain.InboxMessage]](t, libraryRequest(t, api, http.MethodGet, channelAPI(f.scope)+"/inbox?"+query, "", "", nil), http.StatusOK)
	}
	if page := preview("mentions=true"); len(page.Items) != 0 {
		t.Fatal("将普通回复误报为提及")
	}
	first := preview("limit=1")
	if len(first.Items) != 1 || first.Items[0].ID != later.ID || first.Items[0].SenderName != "调查成员" || first.NextCursor == "" {
		t.Fatalf("未读第一页不正确 %+v", first)
	}
	older := preview("before=" + first.NextCursor)
	if len(older.Items) != 1 || older.Items[0].ID != source.SourceMessageID {
		t.Fatalf("未读上一页不正确 %+v", older)
	}
	mark := func(key string, boundary domain.InboxBoundary, status int) {
		t.Helper()
		res := libraryRequest(t, api, http.MethodPost, inboxPath+"/read", key, "", domain.InboxReadInput{Channels: []domain.InboxBoundary{boundary}})
		if res.Code != status {
			t.Fatalf("标已读返回 %d，需要 %d：%s", res.Code, status, res.Body.String())
		}
	}
	mark("before", before.InboxBoundary, http.StatusOK)
	after := get()
	if after.ThroughMessageID != later.ID {
		t.Fatal("误读了点击后到达的消息")
	}
	mark("before", after.InboxBoundary, http.StatusConflict)
	check := func() {
		t.Helper()
		mark("before", before.InboxBoundary, http.StatusOK)
		if got := get(); got != after {
			t.Fatalf("重试后未读边界变化 %+v", got)
		}
		if page := preview(""); len(page.Items) != 1 || page.Items[0].ID != later.ID {
			t.Fatalf("预览与频道计数不符 %+v", page)
		}
		pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, "/api/v1/me/pending-decisions", "", "", nil), http.StatusOK)
		if len(pending.Items) != 1 || pending.Items[0].ID != source.ID || pending.Items[0].Version != source.Version || pending.Items[0].AuthorName != "调查成员" {
			t.Fatalf("已读影响了待决 %+v", pending.Items)
		}
	}
	check()
	api = reopenDecisionREST(t, f)
	check()
	mark("newer", after.InboxBoundary, http.StatusOK)
	mark("older", before.InboxBoundary, http.StatusOK)
	if page := preview(""); len(page.Items) != 0 {
		t.Fatalf("迟到请求回退了边界 %+v", page)
	}
}

func TestInboxReadRequiresEveryMessageInItsOriginalScope(t *testing.T) {
	f := newFixture(t)
	other := sliceChannel(t, f, true)
	name := "群"
	if _, err := f.s.UpdateChannel(f.ctx, other.scope, domain.ScopeUpdate{Name: &name}, key("rename")); err != nil {
		t.Fatal(err)
	}
	var trigger domain.Message
	for _, local := range []fixture{f, other} {
		member := local.member(t, "协作者", domain.Permanent)
		trigger = local.message(t, domain.MessageInput{Content: "核实", RecipientMemberIDs: []domain.ID{member.ID}}, key("ask"+string(member.ID))).Message
	}
	startConsoleProvider(t, f)
	for i := range 2 {
		run := nextConsoleRun(t, f)
		consoleQuestion(t, f, run, "", "缺少周末样本", "question"+string(rune('a'+i)))
	}
	api := libraryAPI(t, f)
	snapshot := func() []domain.InboxChannel {
		return libraryResponse[[]domain.InboxChannel](t, libraryRequest(t, api, http.MethodGet, inboxPath, "", "", nil), http.StatusOK)
	}
	list := snapshot()
	if len(list) != 2 || list[0].ProjectID == list[1].ProjectID || list[0].ChannelName != list[1].ChannelName {
		t.Fatalf("同名频道未隔离 %+v", list)
	}
	first, second := list[0].InboxBoundary, list[1].InboxBoundary
	assertMark := func(key string, status int, channels ...domain.InboxBoundary) {
		t.Helper()
		res := libraryRequest(t, api, http.MethodPost, inboxPath+"/read", key, "", domain.InboxReadInput{Channels: channels})
		if res.Code != status {
			t.Fatalf("标已读返回 %d，需要 %d", res.Code, status)
		}
	}
	assertMark("cross", http.StatusPreconditionFailed, first, domain.InboxBoundary{Scope: second.Scope, ThroughMessageID: first.ThroughMessageID})
	assertMark("own", http.StatusPreconditionFailed, domain.InboxBoundary{Scope: trigger.Scope, ThroughMessageID: trigger.ID})
	assertMark("duplicate", http.StatusBadRequest, first, first)
	if len(snapshot()) != 2 {
		t.Fatal("边界校验失败后部分频道变成已读")
	}
	assertMark("one", http.StatusOK, first)
	if current := snapshot(); len(current) != 1 || current[0] != list[1] {
		t.Fatal("另一项目未读受到影响")
	}
	assertMark("both", http.StatusOK, first, second)
	if len(snapshot()) != 0 {
		t.Fatal("仍有未读")
	}
	var pending domain.Page[domain.Decision]
	consoleREST(t, f, "/api/v1/me/pending-decisions", &pending)
	if len(pending.Items) != 2 {
		t.Fatal("标已读改变了另一项目的决定")
	}
}

func TestInboxReadDoesNotAnswerTaskQuestion(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	before, err := f.s.Inbox(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	q := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "已核对工作日", "task inbox question")
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	list, err := f.s.Inbox(f.ctx)
	if err != nil || len(list) != len(before)+1 || list[0].SubareaID != f.task.ID || list[0].Unread != 1 || list[0].ThroughMessageID != q.SourceMessageID {
		t.Fatalf("未读边界没有指向提问消息 %v", err)
	}
	in := domain.InboxReadInput{Channels: []domain.InboxBoundary{list[0].InboxBoundary}}
	if _, err := f.s.MarkInboxRead(f.ctx, in, key("read task question")); err != nil {
		t.Fatal(err)
	}
	if remaining, err := f.s.Inbox(f.ctx); err != nil || !slices.Equal(remaining, before) {
		t.Fatalf("读子区问题后其他位置的未读发生改变 %v", err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 1 || pending.Items[0].ID != q.ID || pending.Items[0].AnswerID != "" ||
		pending.Items[0].TaskID != f.task.ID || pending.Items[0].AuthorTurnID != owner.identity.TurnID {
		t.Fatalf("已读改变了原轮待答问题 %v", err)
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status == domain.TaskCompleted || task.CompletedAttemptID != "" {
		t.Fatalf("标记已读让任务提前完成 %v", err)
	}
}

func TestInboxReadRejectsArchivedOrDeletedBoundary(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "文档成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "请说明", RecipientMemberIDs: []domain.ID{member.ID}}, key("trigger"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var boundary domain.InboxBoundary
	waitFor(t, func() bool {
		inbox, err := f.s.Inbox(f.ctx)
		if err != nil || len(inbox) != 1 {
			return false
		}
		boundary = inbox[0].InboxBoundary
		return true
	})
	api := libraryAPI(t, f)
	archive := func(value bool, mutation string) {
		t.Helper()
		result := libraryRequest(t, api, http.MethodPatch, channelAPI(f.scope), mutation, "", domain.ScopeUpdate{Archived: &value})
		if result.Code != http.StatusOK {
			t.Fatalf("归档状态变更失败 %d %s", result.Code, result.Body.String())
		}
	}
	archive(true, "archive")
	get := func() []domain.InboxChannel {
		return libraryResponse[[]domain.InboxChannel](t, libraryRequest(t, api, http.MethodGet, inboxPath, "", "", nil), http.StatusOK)
	}
	if len(get()) != 0 {
		t.Fatal("已归档频道仍计入未读")
	}
	preview := libraryRequest(t, api, http.MethodGet, channelAPI(f.scope)+"/inbox", "", "", nil)
	if preview.Code != http.StatusConflict {
		t.Fatalf("归档后请求预览返回 %d", preview.Code)
	}
	mark := func(mutation string, status int) {
		t.Helper()
		result := libraryRequest(t, api, http.MethodPost, inboxPath+"/read", mutation, "", domain.InboxReadInput{Channels: []domain.InboxBoundary{boundary}})
		if result.Code != status {
			t.Fatalf("标已读返回 %d，需要 %d", result.Code, status)
		}
	}
	mark("archived", http.StatusPreconditionFailed)
	archive(false, "restore")
	if len(get()) != 1 {
		t.Fatal("归档使未读丢失")
	}
	mark("restored", http.StatusOK)
	res := libraryRequest(t, api, http.MethodDelete, channelAPI(f.scope), "delete", "", domain.ScopeDeleteInput{ConfirmName: "群"})
	if res.Code != http.StatusOK {
		t.Fatalf("已读上界阻碍删除 %d %s", res.Code, res.Body.String())
	}
	mark("deleted", http.StatusPreconditionFailed)
}
