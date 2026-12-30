package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

type rosterChat struct {
	fixture
	chat  domain.ID
	owner domain.Member
	peer  domain.Bot
}

func newRosterChat(t *testing.T, kind string) rosterChat {
	t.Helper()
	f := rosterChat{fixture: newDirectFixture(t, true, nil)}
	bot := f.documentBot(t, "总管")
	if kind == "direct" {
		f.chat = f.directChat(t, bot, "", "分工").ID
	} else {
		project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "分工", CreateDefaultChannel: true}, key("project"))
		if err != nil {
			t.Fatal(err)
		}
		f.scope = domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}
		if kind == "member" {
			f.owner = f.member(t, "负责人", domain.Permanent)
		} else {
			f.owner = f.joinReferenceBot(t, bot)
		}
	}
	role := "核对账单"
	peer, err := f.s.SaveBot(f.ctx, "", domain.BotInput{Name: "数据同事", Role: "私有流程", ProviderID: "test", PublicRole: &role}, key("peer"))
	if err != nil {
		t.Fatal(err)
	}
	f.peer = peer
	return f
}

func (f rosterChat) send(t *testing.T, text string) domain.RunRequest {
	t.Helper()
	if f.chat == "" {
		return f.referenceTurn(t, f.owner, "", text)
	}
	f.directSend(t, f.chat, text)
	req := nextRun(t, f.p)
	f.directState(t, f.chat, domain.RunSucceeded)
	return req
}

func (f rosterChat) changeBeforeLaunch(t *testing.T, role string) {
	t.Helper()
	f.executor.(*directTestDriver).before = sync.OnceFunc(func() {
		in := domain.BotInput{Name: f.peer.Name, Role: f.peer.Role, ProviderID: f.peer.ProviderID, PublicRole: &role}
		if _, err := f.s.SaveBot(f.ctx, f.peer.ID, in, key("change-"+role)); err != nil {
			t.Error(err)
		}
	})
}

func (f rosterChat) expectBlocked(t *testing.T) {
	t.Helper()
	var msg domain.Message
	if f.chat != "" {
		msg = f.directSend(t, f.chat, "核对分工")
	} else {
		msg = f.message(t, domain.MessageInput{Content: "核对分工", RecipientMemberIDs: []domain.ID{f.owner.ID}}, key("check")).Message
	}
	waitFor(t, func() bool {
		select {
		case req := <-f.p.runs:
			t.Fatalf("撤回后仍执行，包含旧职责 %t，沿用旧会话 %t", strings.Contains(req.Prompt, f.peer.PublicRole), req.NativeSessionID != "")
		default:
		}
		if f.chat != "" {
			a, err := f.s.DirectActivity(f.ctx, f.chat)
			if err != nil {
				t.Fatal(err)
			}
			return a.State == domain.RunFailed
		}
		page, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == msg.ID {
				return run.State == domain.RunNotStarted && run.AcceptedAt == nil
			}
		}
		return false
	})
}

func TestBotRosterRevokedBeforeLaunch(t *testing.T) {
	for _, kind := range []string{"direct", "channel", "member"} {
		t.Run(kind, func(t *testing.T) {
			f := newRosterChat(t, kind)
			if kind == "member" {
				f.joinReferenceBot(t, f.peer.ID)
			}
			f.changeBeforeLaunch(t, "")
			f.expectBlocked(t)
			req := f.send(t, "再看分工")
			if !strings.Contains(req.Prompt, f.peer.Name) || strings.Contains(req.Prompt, f.peer.PublicRole) ||
				strings.Contains(req.Prompt, f.peer.Role) || (kind == "member") == strings.Contains(req.Prompt, "workspace_bots") {
				t.Fatal("新一轮没有按当前的公开范围发送名册")
			}
		})
	}
}

func TestBotRosterSessionVisibility(t *testing.T) {
	t.Run("compaction", testBotRosterCompaction)
	t.Run("unknown", testBotRosterUnknown)
	for _, kind := range []string{"direct", "channel"} {
		t.Run(kind, func(t *testing.T) {
			f := newRosterChat(t, kind)
			f.documentBot(t, "审校")
			role := f.peer.PublicRole
			in := domain.BotInput{Name: f.peer.Name, Role: "私人处理步骤", ProviderID: f.peer.ProviderID, PublicRole: &role}
			var previous domain.ID
			check := func(text string, resume bool) {
				t.Helper()
				req := f.send(t, text)
				if (req.NativeSessionID != "") != resume || (req.SessionID == previous) != resume {
					t.Errorf("%s，实际原生续接 %t，同一会话 %t，预期续接 %t", text, req.NativeSessionID != "", req.SessionID == previous, resume)
				}
				if strings.Contains(req.Prompt, f.peer.PublicRole) != (role != "") || strings.Contains(req.Prompt, in.Role) {
					t.Fatal("公开职责与私有资料的边界有误")
				}
				previous = req.SessionID
			}
			check("问问数据同事", false)
			if _, err := f.s.SaveBot(f.ctx, f.peer.ID, in, key("private")); err != nil {
				t.Fatal(err)
			}
			f.fixture = restartDirectFixture(t, f.fixture)
			check("问问审校", true)
			role = ""
			if _, err := f.s.SaveBot(f.ctx, f.peer.ID, in, key("revoke")); err != nil {
				t.Fatal(err)
			}
			check("重新查一下分工", false)
			check("接着聊", true)
			if _, err := f.s.SetPrimaryBot(f.ctx, f.peer.ID, key("switch")); err != nil {
				t.Fatal(err)
			}
			check("现在谁负责协调", false)
		})
	}
}

func testBotRosterUnknown(t *testing.T) {
	f := newFixture(t)
	owner := f.joinReferenceBot(t, f.documentBot(t, "总管"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	first := f.referenceTurn(t, owner, "", "准备核对分工")
	role := "新同事的公开职责"
	in := domain.BotInput{Name: "新同事", Role: "只给新同事的流程", ProviderID: "test", PublicRole: &role}
	peer, err := f.s.SaveBot(f.ctx, "", in, key("new"))
	if err != nil {
		t.Fatal(err)
	}
	f.p.run = func(_ context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, emit(domain.ProviderEvent{Process: &process})
	}
	f.message(t, domain.MessageInput{Content: "看看新增的同事", RecipientMemberIDs: []domain.ID{owner.ID}}, key("unknown"))
	next := nextRun(t, f.p)
	run := waitProviderRun(t, f, owner.ID, domain.RunUnknown)
	if next.SessionID != first.SessionID || next.NativeSessionID == "" || !strings.Contains(next.Prompt, role) || run.AcceptedAt != nil {
		t.Fatal("未复现原生续聊获得新同事资料后接收未明的情况")
	}
	items, err := f.s.UnknownAttempts(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(items.Items) != 1 {
		t.Fatalf("缺少待对账记录 %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	out, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, items.Items[0].ID, domain.ReconcileInput{
		Process: process, Mode: domain.ReconcileNoWriteOps}, key("reconcile"))
	if err != nil || out.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("未能核对先前运行 %v", err)
	}
	f.p.inspect.Store(domain.ProcessMatching)
	f.p.run = nil
	empty := ""
	in.PublicRole = &empty
	if _, err := f.s.SaveBot(f.ctx, peer.ID, in, key("revoke")); err != nil {
		t.Fatal(err)
	}
	last := f.referenceTurn(t, owner, "", "核对当前分工")
	pending := readTurn(t, last).Pending
	if last.NativeSessionID != "" || last.SessionID == first.SessionID || strings.Contains(last.Prompt, role) ||
		len(pending) != 1 || pending[0].Content != "核对当前分工" {
		t.Fatal("对账后复用了可能收到旧职责的原生会话，或重新派发了未确认输入")
	}
}

func testBotRosterCompaction(t *testing.T) {
	f := newRosterChat(t, "channel")
	compactions := make(chan domain.RunRequest, 2)
	f.executor = attachmentContextProvider{testProvider: f.p, compactions: compactions}
	f.serviceConfig.SummaryGateway = summaryGatewayFunc(fixtureSummary)
	f.fixture = restartDirectFixture(t, f.fixture)
	req := f.send(t, "核对原始分工")
	if !strings.Contains(req.Prompt, f.peer.PublicRole) {
		t.Fatal("原生会话没有收到公开职责")
	}
	compact := func(label string) domain.Session {
		t.Helper()
		if _, err := f.s.CompactSession(f.ctx, f.scope, req.SessionID, key(label)); err != nil {
			t.Fatal(err)
		}
		var current domain.Session
		waitFor(t, func() bool {
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				var err error
				current, err = r.Session(f.scope, req.SessionID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return current.CompactionState != domain.CompactionRequested
		})
		return current
	}
	if session := compact("before"); session.CompactionState != domain.CompactionCompleted || len(compactions) != 1 {
		t.Fatal("原生会话未正常压缩")
	}
	original := <-compactions
	empty := ""
	in := domain.BotInput{Name: f.peer.Name, Role: f.peer.Role, ProviderID: f.peer.ProviderID, PublicRole: &empty}
	if _, err := f.s.SaveBot(f.ctx, f.peer.ID, in, key("revoke")); err != nil {
		t.Fatal(err)
	}
	session := compact("after")
	if len(compactions) != 0 || session.CompactionState != domain.CompactionReplaced || session.NativeSessionID != original.NativeSessionID {
		t.Fatalf("撤回后仍调用旧原生会话或丢失历史，原生请求 %d 次，压缩状态 %s", len(compactions), session.CompactionState)
	}
}

func TestBotRosterCroppedSession(t *testing.T) {
	for _, kind := range []string{"direct", "channel"} {
		t.Run(kind, func(t *testing.T) {
			f := newRosterChat(t, kind)
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				filler := f.peer
				filler.PublicRole = strings.Repeat("审", 80)
				for i := range 32 {
					filler.Name = "Bot-" + strconv.Itoa(i)
					filler.ID = domain.ID(filler.Name)
					if err := tx.SaveBot(filler); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			f.changeBeforeLaunch(t, "复核报表")
			first := f.send(t, "梳理今天的工作")
			if strings.Contains(first.Prompt, string(f.peer.ID)) || !strings.Contains(first.Prompt, "Bot-") {
				t.Fatal("待核对的同事没有被裁剪，或遗漏了整个名册")
			}
			named := f.send(t, "找数据同事")
			if named.NativeSessionID == "" || named.SessionID != first.SessionID || !strings.Contains(named.Prompt, "复核报表") {
				t.Fatal("未披露的同事修改职责后不应丢失会话，点名时应使用最新职责")
			}
			again := f.send(t, "安排明天的工作")
			var packet struct {
				Roster []domain.BotRosterEntry `json:"workspace_bots"`
			}
			if err := json.Unmarshal([]byte(again.Prompt), &packet); err != nil || len(packet.Roster) == 0 ||
				again.NativeSessionID == "" || again.SessionID != first.SessionID {
				t.Fatal("裁剪或排序改变不应导致会话换代")
			}
			for _, entry := range packet.Roster {
				if entry.ID == f.peer.ID {
					t.Fatal("未点名时同事应再次被裁掉")
				}
			}
			f.changeBeforeLaunch(t, "")
			f.expectBlocked(t)
		})
	}
}

func TestBotRosterSkipsOmittedChannelPeer(t *testing.T) {
	f := newRosterChat(t, "member")
	task := openSubarea(t, f.fixture, "复审条目", f.owner.ID)
	nextRun(t, f.p)
	waitFor(t, func() bool {
		state, err := f.s.Task(f.ctx, f.scope, task.ID)
		return err == nil && state.Status == domain.TaskCompleted
	})
	f.joinReferenceBot(t, f.peer.ID)
	f.changeBeforeLaunch(t, "")
	msg := f.message(t, domain.MessageInput{SubareaID: task.ID, Content: "最近进展如何", RecipientMemberIDs: []domain.ID{f.owner.ID}}, key("follow")).Message
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == msg.ID {
				if run.State == domain.RunNotStarted {
					t.Fatalf("不含频道名册的首轮被拦截，原因 %s", run.Reason)
				}
				return run.State == domain.RunSucceeded
			}
		}
		return false
	})
	req := nextRun(t, f.p)
	peer, err := f.s.Bot(f.ctx, f.peer.ID)
	if err != nil || peer.PublicRole != "" || req.NativeSessionID != "" || strings.Contains(req.Prompt, f.peer.Name) ||
		strings.Contains(req.Prompt, f.peer.PublicRole) || strings.Contains(req.Prompt, "workspace_bots") {
		t.Fatal("普通成员子区首轮带入了未获准的同事资料，或没有发生撤回")
	}
}

func TestBotRosterSkipsDelegatedRun(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	child := f.joinReferenceBot(t, f.documentBot(t, "受托同事"))
	peer := f.documentBot(t, "名册里的其他同事")
	run := f.p.run
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if _, err := f.s.SetPrimaryBot(ctx, peer, key("switch")); err != nil {
			t.Error(err)
		}
		return run(ctx, req, emit)
	}
	if _, err := f.s.DelegateWork(f.ctx, f.scope, f.task.ID, domain.DelegationInput{
		DelegateMemberID: child.ID, Question: "复核样本"}, key("delegate")); err != nil {
		t.Fatal(err)
	}
	delegated := f.next(t)
	defer close(delegated.release)
	req := delegated.request
	if delegated.identity.MemberID != child.ID || !req.SingleUse || req.NativeSessionID != "" ||
		strings.Contains(req.Prompt, "workspace_bots") || strings.Contains(req.Prompt, string(peer)) {
		t.Fatal("受限委派受工作区名册影响或带入了无关会话")
	}
}

func TestBotRosterTeamSuggestionAndPlanning(t *testing.T) {
	f := newRosterChat(t, "direct")
	f.executor.(*directTestDriver).reply = func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.SingleUse && req.OpenQuestion != nil {
			return `{"reply":"已整理。","proposal":{"kind":"create_team","bots":[{"name":"报表助手","role":"整理营业报表"}]}}`
		}
		if req.SingleUse {
			return teamResponse
		}
		return "已整理"
	}
	for _, text := range []string{"整理上周的营业报表", "整理本周的营业报表"} {
		sendTeamRequest(t, f.fixture, f.chat, text)
		req := nextRun(t, f.p)
		f.directState(t, f.chat, domain.RunSucceeded)
		if req.SingleUse || !strings.Contains(req.Prompt, f.peer.PublicRole) || strings.Contains(req.Prompt, f.peer.Role) {
			t.Fatal("日常工作未正常使用公开名册")
		}
	}
	f.changeBeforeLaunch(t, "")
	sendTeamRequest(t, f.fixture, f.chat, "整理今天的营业报表")
	stopped := f.directState(t, f.chat, domain.RunFailed)
	if len(f.p.runs) != 0 || !strings.Contains(stopped.Reason, "公开资料") {
		t.Fatal("同事撤回公开职责后仍执行了建议轮次")
	}
	if _, err := f.s.DirectTeamPlan(f.ctx, f.chat, stopped.MessageID); !errors.Is(err, domain.NotFound) {
		t.Fatal("启动前拦截的建议生成了建队方案", err)
	}
	sendTeamRequest(t, f.fixture, f.chat, "整理昨天的营业报表")
	suggestion := teamPlanFor(t, f.fixture, f.chat)
	next := nextRun(t, f.p)
	if suggestion.State != domain.DirectTeamPending || !next.SingleUse || next.NativeSessionID != "" ||
		next.OpenQuestion == nil || next.MCPToken != "" || !strings.Contains(next.Prompt, f.peer.Name) ||
		strings.Contains(next.Prompt, f.peer.PublicRole) || strings.Contains(next.Prompt, f.peer.Role) {
		t.Fatal("新请求没有按撤回后的名册与原任务权限生成待确认建议")
	}
	if fresh := f.send(t, "按当前分工继续"); fresh.NativeSessionID != "" {
		t.Fatal("普通输入沿用了建议轮次的一次性会话")
	}
	f.changeBeforeLaunch(t, "复核发票")
	sendTeamRequest(t, f.fixture, f.chat, "dr eggbot，规划产品团队")
	plan := teamPlanFor(t, f.fixture, f.chat)
	req := nextRun(t, f.p)
	peer, err := f.s.Bot(f.ctx, f.peer.ID)
	if err != nil || peer.PublicRole != "复核发票" || plan.State != domain.DirectTeamPending || !req.SingleUse ||
		req.NativeSessionID != "" || req.OpenQuestion != nil || req.MCPToken != "" ||
		strings.Contains(req.Prompt, "workspace_bots") || strings.Contains(req.Prompt, f.peer.Name) {
		t.Fatal("独立规划未保持公开资料、会话和权限边界")
	}
	teamBotCount(t, f.fixture, 2)
}
