package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

type directTestDriver struct {
	*testProvider
	status domain.ProviderStatus
	pid    atomic.Int32
	active sync.Map
	reply  func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string
	finish func(domain.RunRequest, *domain.ExecutionReceipt) error
	before func()
}

func (d *directTestDriver) OrdinaryKernelRun(string) bool {
	return d.status.Capabilities.OrdinaryKernel
}
func (d *directTestDriver) AccountAuthPresent(context.Context, string, string) bool { return true }
func (d *directTestDriver) Spec(id string) (domain.DriverSpec, bool) {
	return d.status.DriverSpec, id == d.status.ID
}
func (d *directTestDriver) Specs() []domain.DriverSpec {
	return []domain.DriverSpec{d.status.DriverSpec}
}
func (d *directTestDriver) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{d.status}, nil
}
func (d *directTestDriver) LaunchBootID() (string, error) { return "direct-test-boot", nil }
func (d *directTestDriver) GatesLaunch(id string) bool    { return id == d.status.ID }
func (d *directTestDriver) Inspect(_ context.Context, _ string, process domain.ProcessIdentity) (domain.ProcessState, error) {
	if _, ok := d.active.Load(process); ok {
		return domain.ProcessMatching, nil
	}
	return domain.ProcessAbsent, nil
}

func (d *directTestDriver) Run(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	pid := 100 + int(d.pid.Add(1))
	boot, _ := d.LaunchBootID()
	process := domain.ProcessIdentity{PID: pid, PGID: pid, StartedAt: "test", BootID: boot}
	d.active.Store(process, true)
	defer d.active.Delete(process)
	selection := d.status.Selection()
	out := domain.ExecutionReceipt{State: domain.RunNotStarted, Process: process, BoundaryEnforcement: domain.BoundaryEnforced}
	if d.before != nil {
		d.before()
	}
	if err := emit(domain.ProviderEvent{Process: &process, Selection: selection}); err != nil {
		return out, err
	}
	at := time.Now().UTC()
	native := ""
	if d.status.Capabilities.Resume {
		native = "native-" + string(req.SessionID)
	}
	out.AcceptedAt, out.NativeSessionID = &at, native
	if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
		return out, err
	}
	select {
	case d.runs <- req:
	case <-ctx.Done():
		return out, ctx.Err()
	}
	out.Text = "已收到"
	if d.reply != nil {
		out.Text = d.reply(ctx, req, emit)
	}
	done := time.Now().UTC()
	out.State, out.FinishedAt = domain.RunSucceeded, &done
	out.Provider = &domain.ProviderRunEvidence{Selection: selection, Trust: domain.TrustedLocal, Outcome: domain.ModelResponse, ObservedAt: done}
	out.Usage = &domain.Usage{InputTokens: 100, OutputTokens: 20}
	if d.finish != nil {
		err := d.finish(req, &out)
		return out, err
	}
	return out, nil
}

func newDirectFixture(t *testing.T, resume bool, reply func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string) fixture {
	t.Helper()
	return directFixtureWithOptions(t, resume, reply, store.OpenOptions{SyncMode: store.SyncFull})
}

func directFixtureWithOptions(t *testing.T, resume bool, reply func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) string, options store.OpenOptions) fixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "workspace.db")
	db, err := store.OpenWithOptions(path, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	driver := &directTestDriver{testProvider: &testProvider{runs: make(chan domain.RunRequest, 100)}, reply: reply, status: domain.ProviderStatus{
		DriverSpec: domain.DriverSpec{ID: "test", DisplayName: "测试助手", Transport: "test", Capabilities: domain.DriverCapabilities{Direct: true, GatedLaunch: true, Workspace: true, Resume: resume, Quota: true, Accounts: true}, AccountSpec: &domain.AccountSpec{HomeEnvVar: "TEST_HOME", CredentialFile: "test"}},
		Path:       "/test", Version: "1", ExecutableIdentity: "test-bound", Install: domain.InstallPresent, Account: domain.AccountNotRequired,
		BoundaryEnforcement: domain.BoundaryEnforced, CheckedAt: time.Now().UTC(),
	}}
	config := platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}
	s, err := platform.New(config, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, s: s, db: db, p: driver.testProvider, databasePath: path, serviceConfig: config, executor: driver}
}

func (f fixture) directChat(t *testing.T, bot, project domain.ID, title string) domain.DirectChat {
	t.Helper()
	c, err := f.s.CreateDirectChat(f.ctx, domain.DirectChatInput{BotID: bot, ProjectID: project, Title: title}, key(title))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f fixture) directSend(t *testing.T, id domain.ID, content string) domain.Message {
	t.Helper()
	result, err := f.s.SendDirectMessage(f.ctx, id, domain.DirectMessageInput{Content: content}, key(content))
	if err != nil {
		t.Fatal(err)
	}
	if result.Message.DirectChatID != id || result.Message.ChannelID != "" || len(result.Deliveries) != 0 || result.Message.SenderID != domain.LocalUser {
		t.Fatal("发送私聊时创建了错误的身份")
	}
	return result.Message
}

func (f fixture) directState(t *testing.T, id domain.ID, state domain.RunState) domain.DirectActivity {
	t.Helper()
	var current domain.DirectActivity
	waitFor(t, func() bool {
		var err error
		current, err = f.s.DirectActivity(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != state && (current.State == domain.RunUnknown || current.State == domain.RunFailed || current.State == domain.RunAborted) {
			t.Fatalf("私聊等待 %s 时收到 %s %s", state, current.State, current.Reason)
		}
		return current.State == state
	})
	return current
}

func TestDirectChatConcurrentHistories(t *testing.T) {
	release := make(chan struct{})
	late := make(chan func(domain.ProviderEvent) error, 1)
	f := newDirectFixture(t, false, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		marker := "乙的片段"
		if strings.Contains(req.Prompt, "甲二") {
			return "甲二答复"
		}
		if strings.Contains(req.Prompt, "甲一") {
			marker = "甲的片段"
			late <- emit
		}
		if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: marker}}); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
			return ""
		case <-release:
		}
		return marker + "答复"
	})
	bot := f.documentBot(t, "甲乙共用助手")
	a := f.directChat(t, bot, "", "甲窗口")
	b := f.directChat(t, bot, "", "乙窗口")
	first := f.directSend(t, a.ID, "甲一")
	firstReq := nextRun(t, f.p)
	f.directSend(t, a.ID, "甲二")
	f.directSend(t, b.ID, "乙一")
	secondReq := nextRun(t, f.p)
	if !strings.Contains(firstReq.Prompt, "甲一") || strings.Contains(firstReq.Prompt, "甲二") || !strings.Contains(secondReq.Prompt, "乙一") ||
		strings.Contains(secondReq.Prompt, "甲一") || firstReq.SessionID == secondReq.SessionID || firstReq.PromptCacheKey == secondReq.PromptCacheKey ||
		firstReq.CWD == secondReq.CWD || firstReq.MCPToken != "" || firstReq.MCPURL != "" || firstReq.OpenQuestion == nil ||
		firstReq.ClaimToken == "" || firstReq.Boundary == nil || firstReq.Boundary.ProjectWorkDir != firstReq.CWD || strings.Contains(firstReq.Prompt, firstReq.ClaimToken) {
		t.Fatal("两段私聊共用了执行身份、历史或工作区")
	}
	if _, err := firstReq.OpenQuestion(f.ctx, domain.NativeQuestion{Key: "forged", NativeSessionID: "other", Text: "能继续吗？"}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("没有原生接收身份的运行仍可发起提问", err)
	}
	waitFor(t, func() bool {
		x, _ := f.s.DirectActivity(f.ctx, a.ID)
		y, _ := f.s.DirectActivity(f.ctx, b.ID)
		return x.Text == "甲的片段" && y.Text == "乙的片段" && x.TurnID != y.TurnID
	})
	close(release)
	follow := nextRun(t, f.p)
	if strings.Contains(follow.Prompt, "乙一") || !strings.Contains(follow.Prompt, "甲的片段答复") || !strings.Contains(follow.Prompt, "甲一") ||
		!strings.Contains(follow.Prompt, "甲二") || follow.SessionID == firstReq.SessionID || follow.NativeSessionID != "" {
		t.Fatal("不支持续接的 Agent 未按私聊历史恢复")
	}
	f.directState(t, a.ID, domain.RunSucceeded)
	f.directState(t, b.ID, domain.RunSucceeded)
	if err := (<-late)(domain.ProviderEvent{Activity: &domain.ProviderActivity{Text: "过期"}}); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("旧回调未失效 %v", err)
	}
	projects, err := f.s.Projects(f.ctx, domain.PageQuery{})
	if err != nil || len(projects.Items) != 0 {
		t.Fatal("私聊创建了占位项目")
	}
	h, err := f.s.DirectHistory(f.ctx, a.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 2}})
	if err != nil || len(h.Items) != 2 || h.NextCursor == "" || h.Items[0].SenderID != bot || h.Items[0].Content != "甲二答复" {
		t.Fatal("私聊历史或发言身份错误", err)
	}
	older, err := f.s.DirectHistory(f.ctx, a.ID, domain.HistoryQuery{PageQuery: domain.PageQuery{Before: h.NextCursor}})
	if err != nil || len(older.Items) != 2 || older.Items[1].ID != first.ID {
		t.Fatal("历史翻页不完整", err)
	}
	newer, err := f.s.DirectHistory(f.ctx, a.ID, domain.HistoryQuery{AfterSequence: first.Sequence})
	if err != nil || len(newer.Items) != 3 || newer.Items[0].Content != "甲二" {
		t.Fatal("增量历史错误", err)
	}
	api := libraryAPI(t, f)
	historyPath := "/api/v1/direct-chats/" + string(a.ID) + "/messages?"
	sequence := func(m domain.Message) string { return strconv.FormatInt(m.Sequence, 10) }
	if h.NextCursor != sequence(h.Items[1]) || h.Items[1].Sequence >= h.Items[0].Sequence || older.NextCursor != "" || older.Items[0].Sequence <= older.Items[1].Sequence {
		t.Fatal("向前翻页的顺序或游标有误")
	}
	gap := func(after string) domain.Page[domain.Message] {
		t.Helper()
		path := historyPath + "before=" + sequence(h.Items[0]) + "&after_sequence=" + after + "&limit=1"
		return libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, "GET", path, "", "", nil), 200)
	}
	left := gap(sequence(first))
	if len(left.Items) != 1 || left.Items[0].ID != older.Items[0].ID || left.NextCursor != sequence(older.Items[0]) {
		t.Fatal("未按升序返回未读缺口第一页")
	}
	right := gap(left.NextCursor)
	if len(right.Items) != 1 || right.Items[0].ID != h.Items[1].ID || right.NextCursor != "" {
		t.Fatal("缺口末页越过锚点或游标未结束")
	}
	for _, bad := range []string{"after_sequence=-1", "before=invalid", "before=0", "before=2&after_sequence=2", "before=1&after_sequence=3", "message_id=" + string(first.ID) + "&after_sequence=1", "message_id=" + string(first.ID) + "&before=2"} {
		if code := libraryRequest(t, api, "GET", historyPath+bad, "", "", nil).Code; code != 400 {
			t.Fatalf("应拒绝历史查询 %s，收到 %d", bad, code)
		}
	}
	if code := libraryRequest(t, api, "GET", "/api/v1/direct-chats/"+string(b.ID)+"/messages?message_id="+string(first.ID), "", "", nil).Code; code != 404 {
		t.Fatalf("跨聊定位返回 %d", code)
	}
	through := h.Items[0].ID
	for _, at := range []domain.ID{through, first.ID} {
		read, err := f.s.ReadDirectChat(f.ctx, a.ID, domain.DirectReadInput{ThroughMessageID: at}, key("read-"+string(at)))
		if err != nil || read.Unread != 0 || read.ThroughMessageID != through {
			t.Fatal("阅读位置倒退", err)
		}
	}
	if _, err := f.s.ReadDirectChat(f.ctx, b.ID, domain.DirectReadInput{ThroughMessageID: through}, key("wrong-read")); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	list, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(list.Items) != 2 {
		t.Fatal(err)
	}
	for _, chat := range list.Items {
		if chat.ID == b.ID && (chat.Unread != 1 || chat.ThroughMessageID != "" || chat.FirstUnreadMessageID == "" || chat.LastMessageID != chat.FirstUnreadMessageID) {
			t.Fatal("其他私聊的未读发生变化")
		}
	}
}

func TestDirectChatRESTAttachments(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	server := libraryAPI(t, f)
	bot := f.documentBot(t, "文件助手")
	const base = "/api/v1/direct-chats"
	create := func(key string) domain.DirectChat {
		return libraryResponse[domain.DirectChat](t, libraryRequest(t, server, "POST", base, key, "", domain.DirectChatInput{BotID: bot}), 201)
	}
	a, b := create("one"), create("two")
	if a.ID == b.ID || a.ID != create("one").ID || a.Title != "文件助手" || a.BotAvatar.Tint == "" {
		t.Fatal("创建私聊未保留身份或幂等性")
	}
	path := base + "/" + string(a.ID)
	other := base + "/" + string(b.ID)
	if code := libraryRequest(t, server, "GET", path+"/messages", "", "member-token", nil).Code; code != 403 {
		t.Fatalf("成员可读私聊 %d", code)
	}
	for _, field := range []string{"recipient_member_ids", "references", "task_id", "steer_turn_id", "subarea_id", "queue_turn_id", "project_id", "channel_id"} {
		if res := libraryRequest(t, server, "POST", path+"/messages", "invalid", "", map[string]any{"content": "越权", field: nil}); res.Code != 400 {
			t.Fatalf("%s 允许越权字段 %d", field, res.Code)
		}
	}
	upload := func(text string) domain.Attachment {
		req := httptest.NewRequest(http.MethodPost, "http://"+server.Addr+path+"/attachments?name=copy.csv", strings.NewReader(text))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Idempotency-Key", text)
		res := httptest.NewRecorder()
		server.Handler.ServeHTTP(res, req)
		return libraryResponse[domain.Attachment](t, res, 201)
	}
	left, right := upload("separate1"), upload("separate2")
	if left.ID == right.ID || left.ID != upload("separate1").ID || right.DirectChatID != a.ID {
		t.Fatal("同名文件覆盖或上传重复")
	}
	url := func(id domain.ID) string { return "/attachments/" + string(id) + "/content" }
	got := libraryResponse[domain.AttachmentContent](t, libraryRequest(t, server, "GET", path+url(left.ID), "", "", nil), 200)
	if got.Content != "separate1" || got.Attachment.Name != "copy.csv" {
		t.Fatal("未能复读附件内容")
	}
	if res := libraryRequest(t, server, "GET", other+url(left.ID), "", "", nil); res.Code != 404 {
		t.Fatal("其他私聊可读此文件")
	}
	input := domain.DirectMessageInput{AttachmentIDs: []domain.ID{left.ID, right.ID}, Content: path + url(left.ID) + " " + path + url(right.ID)}
	foreign := domain.DirectMessageInput{AttachmentIDs: []domain.ID{left.ID}, Content: other + url(left.ID)}
	if res := libraryRequest(t, server, "POST", other+"/messages", "foreign", "", foreign); res.Code != 404 {
		t.Fatal("其他会话可以投递该文件")
	}
	send := func() domain.MessageResult {
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, server, "POST", path+"/messages", "file-message", "", input), 201)
	}
	msg := send().Message
	if msg.ID != send().Message.ID {
		t.Fatal("重试重复发送")
	}
	req := nextRun(t, f.p)
	var packet struct{ Attachments []struct{ Name, Path string } }
	if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil || len(packet.Attachments) != 2 {
		t.Fatal("执行未收到两个附件")
	}
	for i, file := range packet.Attachments {
		content, err := os.ReadFile(filepath.Join(req.CWD, file.Path))
		if !filepath.IsLocal(file.Path) || err != nil || file.Name != "copy.csv" || string(content) != []string{"separate1", "separate2"}[i] {
			t.Fatal("执行附件的实际内容不匹配", err)
		}
	}
	f.directState(t, a.ID, domain.RunSucceeded)
	if res := libraryRequest(t, server, "POST", path+"/messages", "new-key", "", input); res.Code != 404 {
		t.Fatal("旧附件二次投递")
	}
	if res := libraryRequest(t, server, "POST", other+"/messages", "quote", "", domain.DirectMessageInput{Content: "引用", ReplyToMessageID: msg.ID}); res.Code != 404 {
		t.Fatal("跨聊引用")
	}
	found := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, server, "GET", path+"/messages?message_id="+string(msg.ID), "", "", nil), 200)
	if len(found.Items) != 1 || found.Items[0].ID != msg.ID || found.Items[0].DirectChatID != a.ID {
		t.Fatal("未准确定位消息")
	}
}

func restartDirectFixture(t *testing.T, f fixture) fixture {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := platform.New(f.serviceConfig, f.db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.s = s
	return f
}

func TestDirectPromptKeepsSkillMarkup(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	content := skillMarkdown("review", "核对字段") + strings.Repeat("<li>x && y</li>\n", 2000)
	skill, err := f.s.SaveSkill(f.ctx, domain.SkillInput{Name: "review", Content: content}, key("skill"))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "检查员", Role: "检查数据", ProviderID: "test", Skills: []string{string(skill.ID)}}, key("bot"))
	if err != nil {
		t.Fatal(err)
	}
	chat := f.directChat(t, bot.ID, "", "代码检查")
	msg := f.directSend(t, chat.ID, "核对 <li> 和 & 的使用")
	req := nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunSucceeded)
	var packet struct {
		Skills   []struct{ Content string }
		Messages []domain.Message
	}
	if len(req.Prompt) > 64<<10 || !strings.Contains(req.Prompt, msg.Content) || json.Unmarshal([]byte(req.Prompt), &packet) != nil ||
		len(packet.Messages) != 1 || packet.Messages[0].Content != msg.Content || len(packet.Skills) != 1 || packet.Skills[0].Content != skill.Content {
		t.Fatalf("私聊提示未完整交付原文和技能，实际 %d 字节", len(req.Prompt))
	}
}

func TestDirectChatProjectMemoryAndResume(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "项目助手")
	root := t.TempDir()
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "项目甲", RootPath: root}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.s.CreateChannel(f.ctx, p.ID, domain.ChannelInput{Name: "测试频道"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	memory := f.readBotMemory(t, bot)
	for _, save := range []domain.MemoryAction{
		{Action: "save", Content: "全局词"},
		{Action: "save", Content: "项目特有词", ProjectID: p.ID},
		{Action: "save", Content: "频道特有词", ProjectID: p.ID, ChannelID: ch.ID},
	} {
		memory = f.applyBotMemory(t, memory, save, save.Content)
	}
	a, b := f.directChat(t, bot, "", "无项目"), f.directChat(t, bot, p.ID, "跟进项目")
	send := func(c domain.DirectChat, text string) domain.RunRequest {
		t.Helper()
		f.directSend(t, c.ID, text)
		req := nextRun(t, f.p)
		f.directState(t, c.ID, domain.RunSucceeded)
		if !strings.Contains(req.Prompt, "全局词") || strings.Contains(req.Prompt, "频道特有词") ||
			strings.Contains(req.Prompt, "项目特有词") != (c.ProjectID == p.ID) || req.CWD == root || req.Boundary == nil ||
			len(req.Boundary.WritableRoots) != 0 || len(req.Boundary.ReadOnlyRoots) != 0 {
			t.Fatal("记忆范围或项目授权不匹配")
		}
		return req
	}
	first := send(a, "私密内容")
	bound := send(b, "项目内容")
	if strings.Contains(bound.Prompt, "私密内容") || first.SessionID == bound.SessionID || first.CWD == bound.CWD {
		t.Fatal("绑定项目后沿用了无项目身份")
	}
	f = restartDirectFixture(t, f)
	resume := send(b, "下一项")
	if resume.SessionID != bound.SessionID || resume.NativeSessionID != "native-"+string(bound.SessionID) || strings.Contains(resume.Prompt, "项目内容") {
		t.Fatal("重启后无法按原会话续接，或重复投递了历史")
	}
	if current := f.readBotMemory(t, bot); current.Revision != memory.Revision {
		t.Fatal("私聊写入长期记忆")
	}
	f.applyBotMemory(t, memory, domain.MemoryAction{Action: "save", Content: "新资料", ProjectID: p.ID}, "new-memory")
	rotated := send(b, "新要求")
	if rotated.SessionID == bound.SessionID || rotated.NativeSessionID != "" || !strings.Contains(rotated.Prompt, "项目内容") ||
		!strings.Contains(rotated.Prompt, "下一项") || !strings.Contains(rotated.Prompt, "新资料") || strings.Contains(rotated.Prompt, "私密内容") {
		t.Fatal("记忆更新后会话或历史范围错误")
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archived}, key("archive")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DirectHistory(f.ctx, b.ID, domain.HistoryQuery{}); err == nil {
		t.Fatal("仍能读已归档项目私聊")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, b.ID, domain.DirectMessageInput{Content: "新要求"}, key("新要求")); err == nil {
		t.Fatal("幂等结果绕过归档检查")
	}
	if _, err := f.s.CreateDirectChat(f.ctx, domain.DirectChatInput{BotID: bot, ProjectID: p.ID}, key("archived")); !errors.Is(err, domain.Conflict) {
		t.Fatal(err)
	}
	if _, err := f.s.CreateDirectChat(f.ctx, domain.DirectChatInput{BotID: bot, ProjectID: "deleted"}, key("invalid")); !errors.Is(err, domain.NotFound) {
		t.Fatal(err)
	}
	list, err := f.s.DirectChats(f.ctx, domain.PageQuery{})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != a.ID {
		t.Fatal("归档后私聊列表错误", err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.InsertExecutionNode("remote"); err != nil {
			return err
		}
		return tx.InsertProject(domain.Project{ID: "other", WorkspaceID: p.WorkspaceID, NodeID: "remote", ProjectInput: domain.ProjectInput{Name: "远端"}, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateDirectChat(f.ctx, domain.DirectChatInput{BotID: bot, ProjectID: "other"}, key("remote")); !errors.Is(err, domain.Forbidden) {
		t.Fatal("接受其他执行节点", err)
	}
}

func TestDirectChatAccountingQuotaAndUnknown(t *testing.T) {
	release := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "已核对"
	})
	driver := f.executor.(*directTestDriver)
	driver.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
		if strings.Contains(req.Prompt, "异常") {
			r.BoundaryEnforcement = domain.BoundaryUnavailable
			return nil
		}
		r.Accounting = &domain.InferenceAccounting{Complete: true, Usage: r.Usage, Cost: &domain.MonetaryCost{Basis: domain.CostProviderReported, Currency: "USD", Amount: "0.04"}}
		return nil
	}
	bot := f.documentBot(t, "计费助手")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "对账"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.directChat(t, bot, p.ID, "绑定"), f.directChat(t, bot, "", "其他")
	cfg := budgetConfig()
	cfg.Limits = append(cfg.Limits, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: p.ID, LimitUSD: .3})
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("budget")); err != nil {
		t.Fatal(err)
	}
	account, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "test", Label: "测试账号"}, key("account"))
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := f.s.UpdateProviderAccount(f.ctx, account.ID, domain.ProviderAccountUpdate{Revision: 1, Default: &yes}, key("default")); err != nil {
		t.Fatal(err)
	}
	saveQuota := func(pct float64) {
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "test", AccountID: account.ID}, AuthRevision: 1,
				Status: "ok", UpdatedAt: time.Now().UTC(), Windows: []domain.QuotaWindow{{Key: "primary", UsedPercent: pct}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	saveQuota(100)
	if _, err := f.s.SendDirectMessage(f.ctx, a.ID, domain.DirectMessageInput{Content: "请求"}, key("请求")); !errors.Is(err, domain.Conflict) {
		t.Fatal("超额仍可发起调用", err)
	}
	saveQuota(1)
	f.directSend(t, a.ID, "请求")
	req := nextRun(t, f.p)
	if req.AccountID != account.ID || req.AccountRevision != 1 || req.AccountHome == "" || req.Boundary == nil || len(req.Boundary.WritableRoots) != 1 ||
		req.AccountHome != req.Boundary.WritableRoots[0] {
		t.Fatal("未使用默认账号或授权范围有误")
	}
	budget := func() domain.BudgetReport {
		v, err := f.s.Budgets(f.ctx)
		if err != nil || len(v.Limits) != 2 {
			t.Fatal(err)
		}
		return v
	}
	for _, limit := range budget().Limits {
		if limit.ReservedUSD != .2 {
			t.Fatalf("未预留两级预算 %+v", limit)
		}
	}
	if _, err := f.s.SendDirectMessage(f.ctx, b.ID, domain.DirectMessageInput{Content: "重入"}, key("busy")); !errors.Is(err, domain.Conflict) {
		t.Fatal("并发越过预留", err)
	}
	close(release)
	state := f.directState(t, a.ID, domain.RunSucceeded)
	for _, limit := range budget().Limits {
		if limit.ActualUSD != .04 || limit.ReservedUSD != 0 {
			t.Fatalf("未按实际用量结算 %+v", limit)
		}
	}
	for _, q := range []domain.UsageQuery{{}, {RunID: state.TurnID}, {SessionID: req.SessionID}, {Scope: domain.Scope{ProjectID: p.ID}}, {AccountID: account.ID}} {
		usage, err := f.s.Usage(f.ctx, q)
		if err != nil || len(usage.Items) != 1 || usage.Totals.ActualUSD != .04 || usage.Totals.Input != 100 ||
			usage.Items[0].DirectChatID != a.ID || usage.Items[0].BotID != bot || usage.Items[0].MemberID != "" || usage.Items[0].ChannelID != "" ||
			usage.Items[0].AccountID != account.ID || usage.Items[0].ProjectID != p.ID {
			t.Fatalf("用量归因错误 %+v %v", usage, err)
		}
	}
	f.directSend(t, b.ID, "异常")
	nextRun(t, f.p)
	f.directState(t, b.ID, domain.RunUnknown)
	v := budget()
	if v.Limits[0].ReservedUSD != .2 || v.Limits[1].ReservedUSD != 0 {
		t.Fatal("未知回执释放了预留或错误占用项目预算")
	}
	f = restartDirectFixture(t, f)
	f.directState(t, b.ID, domain.RunUnknown)
	h, err := f.s.DirectHistory(f.ctx, b.ID, domain.HistoryQuery{})
	if err != nil || len(h.Items) != 1 || h.Items[0].SourceKind != domain.SourceUser {
		t.Fatal("未知执行发布了成功消息")
	}
	if _, err := f.s.SendDirectMessage(f.ctx, b.ID, domain.DirectMessageInput{Content: "继续"}, key("retry")); !errors.Is(err, domain.Conflict) {
		t.Fatal("对账前继续运行", err)
	}
	select {
	case <-f.p.runs:
		t.Fatal("重放了未知请求")
	default:
	}
}

func TestDirectChatSharedCapacity(t *testing.T) {
	directDone, channelDone := make(chan struct{}), make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		end := directDone
		if req.MCPToken != "" {
			end = channelDone
		}
		select {
		case <-ctx.Done():
		case <-end:
		}
		return "收到"
	})
	f.serviceConfig.MaxActive = 1
	f = restartDirectFixture(t, f)
	bot := f.documentBot(t, "共用运行名额")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "共用容量", CreateDefaultChannel: true}, key("shared project"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
	m := f.member(t, "同一服务商", domain.Permanent)
	first := f.directChat(t, bot, "", "先执行")
	second := f.directChat(t, bot, "", "后执行")
	f.directSend(t, first.ID, "占用运行名额")
	nextRun(t, f.p)
	f.message(t, domain.MessageInput{Content: "频道执行", RecipientMemberIDs: []domain.ID{m.ID}}, key("channel execution"))
	waitFor(t, func() bool {
		var queued bool
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			wakes, err := r.WakeupQueue(10, domain.Wakeup{})
			queued = len(wakes) > 0
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return queued
	})
	select {
	case <-f.p.runs:
		t.Fatal("频道执行超出共享容量")
	case <-time.After(650 * time.Millisecond):
	}
	close(directDone)
	if req := nextRun(t, f.p); req.MCPToken == "" {
		t.Fatal("未轮到频道运行")
	}
	f.directSend(t, second.ID, "等待频道释放")
	select {
	case <-f.p.runs:
		t.Fatal("私聊越过频道运行限制")
	case <-time.After(650 * time.Millisecond):
	}
	f.directState(t, second.ID, domain.DirectQueued)
	close(channelDone)
	if req := nextRun(t, f.p); req.MCPToken != "" || !strings.Contains(req.Prompt, "等待频道释放") {
		t.Fatal("等待的私聊未启动")
	}
	f.directState(t, second.ID, domain.RunSucceeded)
}

func TestDirectChatRestartDoesNotReplayAccepted(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "重启恢复")
	a, b, c := f.directChat(t, bot, "", "已接收"), f.directChat(t, bot, "", "启动中"), f.directChat(t, bot, "", "独立排队")
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, chat := range []domain.DirectChat{a, b, c} {
			at := time.Now().UTC()
			msg, err := tx.InsertDirectMessage(domain.Message{ID: "msg-" + chat.ID, DirectChatID: chat.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: chat.Title, CreatedAt: at})
			if err != nil {
				return err
			}
			if err := tx.EnqueueDirectTurn("turn-"+chat.ID, msg); err != nil {
				return err
			}
			if chat.ID == c.ID {
				continue
			}
			turn, err := tx.DirectTurn("turn-" + chat.ID)
			if err != nil {
				return err
			}
			turn.SessionID, turn.Generation, turn.Route.ProviderID = chat.Session.ID, 1, "test"
			turn.ClaimToken = "original"
			turn.State, turn.Process.BootID = domain.RunStarting, "launch-gated:direct-test-boot"
			if chat.ID == a.ID {
				turn.State, turn.AcceptedAt = domain.RunRunning, &at
				turn.Process = domain.ProcessIdentity{PID: 200, PGID: 200, StartedAt: "test", BootID: "direct-test-boot"}
			}
			if err := tx.UpdateDirectTurn(turn, ""); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f = restartDirectFixture(t, f)
	f.directState(t, a.ID, domain.RunUnknown)
	failed := f.directState(t, b.ID, domain.RunFailed)
	if notice := f.directNotice(t, b.ID, "msg-"+b.ID, b.Title); notice.ID != failed.MessageID || !strings.Contains(notice.Content, "尚未启动") {
		t.Fatal("启动前中断的提示缺失")
	}
	if req := nextRun(t, f.p); !strings.Contains(req.Prompt, "独立排队") {
		t.Fatal("重启后重放了已接收的执行")
	}
	f.directState(t, c.ID, domain.RunSucceeded)
	select {
	case <-f.p.runs:
		t.Fatal("重复运行")
	default:
	}
}

func TestDirectChatRevokedLaunchAndSandbox(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "核验启动身份")
	chat := f.directChat(t, bot, "", "启动条件")
	d := f.executor.(*directTestDriver)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	d.status.BoundaryEnforcement = domain.BoundaryUnavailable
	f = restartDirectFixture(t, f)
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "消息"}, key("test")); !errors.Is(err, domain.Unavailable) {
		t.Fatal("无边界时放行", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	d.status.BoundaryEnforcement = domain.BoundaryEnforced
	d.status.Capabilities.OrdinaryKernel, d.status.Capabilities.Direct = true, false
	f = restartDirectFixture(t, f)
	f.directSend(t, chat.ID, "先运行")
	req := nextRun(t, f.p)
	if !req.OrdinaryKernel || req.Boundary == nil || req.Trust != domain.TrustedLocal {
		t.Fatal("普通沙箱被降级")
	}
	f.directState(t, chat.ID, domain.RunSucceeded)
	statuses, err := f.s.Providers(f.ctx)
	if err != nil || len(statuses) != 1 || statuses[0].Trust != domain.OSKernelSandbox {
		t.Fatal("未记录已核实的沙箱", err)
	}
	d.before = func() {
		_, err := f.s.SaveBot(f.ctx, bot, domain.BotInput{Name: "核验启动身份", Role: "新角色", ProviderID: "test"}, key("revoke"))
		if err != nil {
			t.Error(err)
		}
	}
	f.directSend(t, chat.ID, "启动前改变授权")
	f.directState(t, chat.ID, domain.RunFailed)
	select {
	case <-f.p.runs:
		t.Fatal("旧上下文越过启动检查")
	default:
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	d.before = nil
	d.status.Capabilities.OrdinaryKernel, d.status.Capabilities.Direct = false, true
	f = restartDirectFixture(t, f)
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "继续"}, key("downgrade")); !errors.Is(err, domain.Conflict) {
		t.Fatal("重启后允许降低执行边界", err)
	}
}

func TestDirectChatPendingChargeAndExhaustion(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	chat := f.directChat(t, f.documentBot(t, "账单"), "", "额度")
	driver := f.executor.(*directTestDriver)
	driver.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.Usage = nil
		if strings.Contains(req.Prompt, "耗尽") {
			r.State, r.Provider.Outcome = domain.RunFailed, domain.ModelQuotaExhausted
		}
		return nil
	}
	cfg := budgetConfig()
	prices := cfg.Rates
	cfg.Rates = []domain.BudgetRate{}
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("no-rate")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "缺价"}, key("no-price")); !errors.Is(err, domain.Conflict) {
		t.Fatal("未设置单价仍放行", err)
	}
	cfg.Rates, cfg.Revision = prices, 1
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("with-rate")); err != nil {
		t.Fatal(err)
	}
	f.directSend(t, chat.ID, "缺少费用")
	nextRun(t, f.p)
	turn := f.directState(t, chat.ID, domain.RunSucceeded)
	v, err := f.s.Budgets(f.ctx)
	if err != nil || len(v.Pending) != 1 || v.Pending[0].TurnID != turn.TurnID || v.Limits[0].ReservedUSD != .2 {
		t.Fatal("终态无计费证据未保留待核对金额", err)
	}
	v, err = f.s.SettleBudget(f.ctx, turn.TurnID, .02, key("settle"))
	if err != nil || len(v.Pending) != 0 || v.Limits[0].ActualUSD != .02 || v.Limits[0].ReservedUSD != 0 {
		t.Fatal("私聊待核对费用未结算", err)
	}
	f.directSend(t, chat.ID, "耗尽")
	nextRun(t, f.p)
	f.directState(t, chat.ID, domain.RunFailed)
	if _, err := f.s.SaveBudgets(f.ctx, domain.BudgetConfig{Revision: 2, Limits: []domain.BudgetLimit{}, Rates: prices}, key("remove-limit")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SendDirectMessage(f.ctx, chat.ID, domain.DirectMessageInput{Content: "继续"}, key("quota")); !errors.Is(err, domain.Conflict) {
		t.Fatal("未记录已核实的额度耗尽", err)
	}
	select {
	case <-f.p.runs:
		t.Fatal("额度耗尽自动重放")
	default:
	}
}
