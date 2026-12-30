package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

func TestDirectChatRetainsReadOnlyProjectHistory(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	root := t.TempDir()
	original := filepath.Join(root, "report.csv")
	if err := os.WriteFile(original, []byte("不可修改"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "月报", RootPath: root, CreateDefaultChannel: true}, key("original"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "独立项目"}, key("other"))
	if err != nil {
		t.Fatal(err)
	}
	bot := f.documentBot(t, "整理员")
	f.applyBotMemory(t, f.readBotMemory(t, bot), domain.MemoryAction{Action: "save", Content: "内部核算规则", ProjectID: p.ID}, "memory")
	bound := f.directChat(t, bot, p.ID, "原始报表")
	peer := f.directChat(t, bot, p.ID, "同项目的另一段私聊")
	free := f.directChat(t, bot, "", "独立聊天")
	unrelated := f.directChat(t, bot, other.ID, "其他项目聊天")
	cfg := budgetConfig()
	cfg.Limits = append(cfg.Limits, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: p.ID, LimitUSD: .3})
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("budget")); err != nil {
		t.Fatal(err)
	}
	file, err := f.s.UploadDirectAttachment(f.ctx, bound.ID, "海棠.csv", strings.NewReader("内部表格"), "same-file")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/direct-chats/" + string(bound.ID)
	url := path + "/attachments/" + string(file.ID) + "/content"
	in := domain.DirectMessageInput{Content: "核对原表\n[海棠.csv](" + url + ")", AttachmentIDs: []domain.ID{file.ID}}
	sent, err := f.s.SendDirectMessage(f.ctx, bound.ID, in, key("posted"))
	if err != nil {
		t.Fatal(err)
	}
	first := nextRun(t, f.p)
	if !strings.Contains(first.Prompt, "内部核算规则") {
		t.Fatal("项目记忆未绑定")
	}
	done := f.directState(t, bound.ID, domain.RunSucceeded)
	if _, err := f.s.ReadDirectChat(f.ctx, bound.ID, domain.DirectReadInput{ThroughMessageID: sent.Message.ID}, key("read-source")); err != nil {
		t.Fatal(err)
	}
	ch := domain.Scope{ProjectID: p.ID, ChannelID: p.DefaultChannelID}
	if _, err := f.s.DeleteScope(f.ctx, ch, domain.ScopeDeleteInput{ConfirmName: "日常"}, key("channel-only")); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.s.SendDirectMessage(f.ctx, bound.ID, in, key("posted")); err != nil || replay.Message.ID != sent.Message.ID {
		t.Fatal("删除频道改变了私聊的发送回执", err)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectHistory(f.ctx, bound.ID, domain.HistoryQuery{}); !errors.Is(err, domain.NotFound) {
		t.Fatal("归档状态不符", err)
	}
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archived}, key("restore")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.DirectAttachmentContent(f.ctx, bound.ID, file.ID); err != nil || got.Content != "内部表格" {
		t.Fatal("恢复后附件不可用", err)
	}
	finalName := "已核对的月报"
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Name: &finalName}, key("rename")); err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: p.ID}
	if _, err := f.s.DeleteScope(f.ctx, scope, domain.ScopeDeleteInput{ConfirmName: p.Name}, key("old-name")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("未校验最终项目名", err)
	}
	receipt, err := f.s.DeleteScope(f.ctx, scope, domain.ScopeDeleteInput{ConfirmName: finalName}, key("delete"))
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := f.s.DeleteScope(f.ctx, scope, domain.ScopeDeleteInput{ConfirmName: finalName}, key("delete")); err != nil || replay != receipt {
		t.Fatal("删除重试不幂等", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.db = db
	f = restartDirectFixture(t, f)
	api := libraryAPI(t, f)
	chats := libraryResponse[domain.Page[domain.DirectChat]](t, libraryRequest(t, api, "GET", "/api/v1/direct-chats", "", "", nil), 200)
	if len(chats.Items) != 4 {
		t.Fatalf("重启后私聊数 %d", len(chats.Items))
	}
	for _, c := range chats.Items {
		retired := c.ID == bound.ID || c.ID == peer.ID
		if c.ReadOnly != retired || retired && (c.ProjectID != "" || c.ProjectName != finalName) {
			t.Fatal("只读标记或原项目名不符")
		}
		if c.ID == bound.ID && (c.ThroughMessageID != sent.Message.ID || c.Unread != 1 || c.LastMessageID != done.MessageID) {
			t.Fatal("阅读位置或未读数丢失")
		}
	}
	history := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, "GET", path+"/messages", "", "", nil), 200)
	if len(history.Items) != 2 || history.Items[0].ID != done.MessageID || history.Items[1].ID != sent.Message.ID ||
		history.Items[1].Content != in.Content || history.Items[1].ProjectID != "" || history.Items[0].DirectChatID != bound.ID {
		t.Fatal("删除后原始私聊记录失真")
	}
	read := libraryResponse[domain.DirectChat](t, libraryRequest(t, api, "POST", path+"/read", "after-delete", "", domain.DirectReadInput{ThroughMessageID: done.MessageID}), 200)
	if !read.ReadOnly || read.Unread != 0 || read.ThroughMessageID != done.MessageID {
		t.Fatal("只读历史不能更新阅读位置")
	}
	if activity, err := f.s.DirectActivity(f.ctx, bound.ID); err != nil || !reflect.DeepEqual(activity, domain.DirectActivity{}) {
		t.Fatal("只读历史仍显示运行", err)
	}
	if code := libraryRequest(t, api, "GET", url, "", "", nil).Code; code != 403 {
		t.Fatalf("原附件内容返回 %d", code)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		c, err := r.DirectChat(bound.ID)
		if err != nil {
			return err
		}
		if c.Session != (domain.DirectSession{}) {
			t.Fatal("已删除项目仍持有原生会话")
		}
		a, err := r.DirectAttachment(bound.ID, file.ID)
		if err != nil {
			return err
		}
		if a.Name != file.Name || a.SourceMessageID != sent.Message.ID || a.Size != file.Size {
			t.Fatal("历史附件元数据丢失")
		}
		files, err := r.DirectMessageFiles(bound.ID, sent.Message.ID)
		if err != nil || len(files) != 0 {
			t.Fatal("已删除项目仍可向执行提供附件", err)
		}
		messages, err := r.DirectContext(bound.ID, 0, history.Items[0].Sequence+1)
		if err != nil || len(messages) != 0 {
			t.Fatal("只读历史仍可作为执行上下文", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	budget, err := f.s.Budgets(f.ctx)
	if err != nil || len(budget.Limits) != 1 || budget.Limits[0].EstimatedUSD != .014 || budget.Limits[0].ReservedUSD != 0 {
		t.Fatal("历史工作区费用归集错误", err)
	}
	rebuilt, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: finalName}, key("recreate"))
	if err != nil || rebuilt.ID == p.ID {
		t.Fatal("同名项目未获得新身份", err)
	}
	usage, err := f.s.Usage(f.ctx, domain.UsageQuery{Scope: scope})
	if err != nil || len(usage.Items) != 1 || usage.Items[0].DirectChatID != bound.ID || usage.Items[0].AccountID != "host:test" ||
		usage.Items[0].ProviderID != "test" || usage.Items[0].ProjectName != finalName || usage.Items[0].SessionID != first.SessionID {
		t.Fatal("私聊费用失去原项目、账号或运行身份", err)
	}
	if report, err := f.s.Usage(f.ctx, domain.UsageQuery{Scope: domain.Scope{ProjectID: rebuilt.ID}}); err != nil || len(report.Items) != 0 {
		t.Fatal("同名新项目继承旧账单", err)
	}
	for _, idem := range []string{"posted", "fresh"} {
		if _, err := f.s.SendDirectMessage(f.ctx, bound.ID, in, key(idem)); !errors.Is(err, domain.Forbidden) {
			t.Fatal("原私聊允许发送或旧请求重放", err)
		}
	}
	if _, err := f.s.CreateDirectChat(f.ctx, bound.DirectChatInput, key(bound.Title)); !errors.Is(err, domain.NotFound) {
		t.Fatal("删除后允许重建失效绑定", err)
	}
	body := strings.NewReader("内部表格")
	if _, err := f.s.UploadDirectAttachment(f.ctx, bound.ID, file.Name, body, "same-file"); !errors.Is(err, domain.Forbidden) || body.Len() != len("内部表格") {
		t.Fatal("只读私聊仍接收上传内容", err)
	}
	if _, err := f.s.ReconcileDirectChat(f.ctx, bound.ID, domain.DirectReconcileInput{TurnID: done.TurnID}, key("reconcile")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("已删除项目仍允许对账", err)
	}
	for _, c := range []domain.DirectChat{free, unrelated, f.directChat(t, bot, rebuilt.ID, "新项目")} {
		f.directSend(t, c.ID, "独立核对"+c.Title)
		next := nextRun(t, f.p)
		if next.CWD == first.CWD || next.SessionID == first.SessionID || next.NativeSessionID != "" || strings.Contains(next.Prompt, "内部核算规则") || strings.Contains(next.Prompt, "海棠.csv") {
			t.Fatal("旧私聊目录、附件、记忆或会话外泄")
		}
		f.directState(t, c.ID, domain.RunSucceeded)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "不可修改" {
		t.Fatal("改动了用户的原目录", err)
	}
	select {
	case <-f.p.runs:
		t.Fatal("原私聊重新执行")
	default:
	}
}

func TestDirectChatDeleteRequiresSettledExecution(t *testing.T) {
	hold := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, _ domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		select {
		case <-hold:
		case <-ctx.Done():
		}
		return "未确认"
	})
	driver := f.executor.(*directTestDriver)
	driver.finish = func(_ domain.RunRequest, r *domain.ExecutionReceipt) error { r.State = domain.RunUnknown; return nil }
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "受保护的项目"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, f.documentBot(t, "核对员"), p.ID, "待核对")
	remove := func() error {
		_, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: p.ID}, domain.ScopeDeleteInput{ConfirmName: p.Name}, key("remove"))
		return err
	}
	f.directSend(t, chat.ID, "处理中")
	nextRun(t, f.p)
	if err := remove(); !errors.Is(err, domain.Conflict) {
		t.Fatal("删除了运行中的私聊项目", err)
	}
	close(hold)
	state := f.directState(t, chat.ID, domain.RunUnknown)
	if err := remove(); !errors.Is(err, domain.Conflict) {
		t.Fatal("删除了未核对的私聊项目", err)
	}
	input := domain.DirectReconcileInput{TurnID: state.TurnID}
	if _, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, input, key("receipt")); err != nil {
		t.Fatal(err)
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, input, key("receipt")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("重放了已解除绑定的核对回执", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		k := key("receipt")
		_, err := r.Idempotency(domain.IdempotencyRecord{Operation: "reconcile_direct_chat", ActorID: domain.LocalUser, ScopeID: chat.ID, Key: k.Key, PayloadSHA256: k.PayloadSHA256})
		return err
	}); !errors.Is(err, domain.NotFound) {
		t.Fatal("原核对结果未失效", err)
	}
	h, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
	if err != nil || len(h.Items) != 2 || h.Items[0].SourceKind != domain.SourcePlatform {
		t.Fatal("对账后的历史未保留", err)
	}
}
