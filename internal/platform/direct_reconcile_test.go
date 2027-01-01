package platform_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func (f fixture) directNotice(t *testing.T, chat, source domain.ID, excerpt string) domain.Message {
	t.Helper()
	page, err := f.s.DirectHistory(f.ctx, chat, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var notice domain.Message
	for _, msg := range page.Items {
		if msg.SourceKind != domain.SourcePlatform || msg.ReplyToMessageID != source {
			continue
		}
		if notice.ID != "" || msg.DirectChatID != chat || msg.SenderID != domain.Platform || msg.QuotedSourceKind != domain.SourceUser ||
			msg.QuoteExcerpt != excerpt || msg.Content == "" || strings.Contains(msg.Content, "private-receipt") {
			t.Fatalf("平台提示重复、定位错误或泄漏原始回执，消息 %s", msg.ID)
		}
		notice = msg
	}
	if notice.ID == "" {
		t.Fatal("缺少引用原私聊输入的失败提示")
	}
	return notice
}

func TestDirectChatReconcileExitedProject(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	driver := f.executor.(*directTestDriver)
	driver.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
		r.State, r.Reason = domain.RunUnknown, "private-receipt-"+req.ClaimToken
		return nil
	}
	bot := f.documentBot(t, "核对员")
	p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "项目仅关联记忆", CreateDefaultChannel: true}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.directChat(t, bot, p.ID, "待核对"), f.directChat(t, bot, "", "其他私聊")
	cfg := budgetConfig()
	cfg.Limits = append(cfg.Limits, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: p.ID, LimitUSD: .3})
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("budget")); err != nil {
		t.Fatal(err)
	}
	source := f.directSend(t, a.ID, "未能确认的请求")
	req := nextRun(t, f.p)
	unknown := f.directState(t, a.ID, domain.RunUnknown)
	if unknown.MessageID != "" {
		t.Fatal("未核实结果时已发布消息")
	}
	turn := func() domain.DirectTurn {
		t.Helper()
		var current domain.DirectTurn
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			var err error
			current, err = r.DirectTurn(unknown.TurnID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return current
	}
	prior := turn()
	if prior.ProcessExitedAt == nil || prior.Receipt == nil || prior.Receipt.Usage == nil {
		t.Fatal("缺少退出证据或原始用量")
	}
	archive := true
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archive}, key("archive")); !errors.Is(err, domain.Conflict) {
		t.Fatal("核对前允许归档", err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, domain.Scope{ProjectID: p.ID, ChannelID: p.DefaultChannelID}, domain.ScopeUpdate{Archived: &archive}, key("channel")); err != nil {
		t.Fatal("私聊阻塞无关频道归档", err)
	}
	if _, err := f.s.SettleBudget(f.ctx, prior.ID, .05, key("settle")); !errors.Is(err, domain.Conflict) {
		t.Fatal("未核实结果已经可核销", err)
	}
	f = restartDirectFixture(t, f)
	server := libraryAPI(t, f)
	path := func(chat domain.ID) string { return "/api/v1/direct-chats/" + string(chat) + "/reconcile" }
	input := domain.DirectReconcileInput{TurnID: prior.ID}
	for _, tc := range []struct {
		chat  domain.ID
		token string
		body  any
		want  int
	}{
		{b.ID, "", input, 404}, {a.ID, "member", input, 403}, {a.ID, "", domain.DirectReconcileInput{}, 400},
		{a.ID, "", map[string]any{"turn_id": prior.ID, "force": true}, 400},
	} {
		if code := libraryRequest(t, server, "POST", path(tc.chat), "reconcile", tc.token, tc.body).Code; code != tc.want {
			t.Fatalf("核对请求返回 %d，期望 %d", code, tc.want)
		}
	}
	driver.active.Store(prior.Process, true)
	defer driver.active.Delete(prior.Process)
	for range 2 {
		out := libraryResponse[domain.DirectReconcileResult](t, libraryRequest(t, server, "POST", path(a.ID), "reconcile", "", input), 200)
		if out.DirectChatID != a.ID || out.TurnID != prior.ID || out.State != domain.RunFailed {
			t.Fatal("对账回执不符")
		}
	}
	if code := libraryRequest(t, server, "POST", path(a.ID), "another", "", input).Code; code != 412 {
		t.Fatal("过期对账重复写入", code)
	}
	notice := f.directNotice(t, a.ID, source.ID, source.Content)
	v := f.directState(t, a.ID, domain.RunFailed)
	after := turn()
	if notice.ID != v.MessageID || notice.Content != v.Reason || strings.Contains(notice.Content, req.ClaimToken) ||
		after.Process != prior.Process || after.ProcessExitedAt == nil || !after.ProcessExitedAt.Equal(*prior.ProcessExitedAt) ||
		after.Receipt == nil || after.Receipt.State != domain.RunUnknown || after.Receipt.Usage == nil || *after.Receipt.Usage != *prior.Receipt.Usage || after.Route != prior.Route {
		t.Fatal("对账改变了原始证据或未持久化结论")
	}
	budget, err := f.s.Budgets(f.ctx)
	if err != nil || len(budget.Pending) != 1 || budget.Pending[0].TurnID != prior.ID || len(budget.Limits) != 2 {
		t.Fatal("未转入待核销", err)
	}
	for _, limit := range budget.Limits {
		if limit.ReservedUSD != .2 || limit.ActualUSD != 0 || limit.EstimatedUSD != 0 {
			t.Fatal("自动释放或结算了不明费用")
		}
	}
	if _, err := f.s.UpdateProject(f.ctx, p.ID, domain.ScopeUpdate{Archived: &archive}, key("archive")); err != nil {
		t.Fatal("确认退出并核对后项目仍不可归档", err)
	}
	if code := libraryRequest(t, server, "POST", path(a.ID), "reconcile", "", input).Code; code != 404 {
		t.Fatal("归档后可重放核对回执", code)
	}
	budget, err = f.s.SettleBudget(f.ctx, prior.ID, .05, key("settle"))
	if err != nil || len(budget.Pending) != 0 || budget.Limits[0].ActualUSD != .05 || budget.Limits[0].ReservedUSD != 0 {
		t.Fatal("费用无法手动核销", err)
	}
	select {
	case <-f.p.runs:
		t.Fatal("未知请求发生重放")
	default:
	}
}

type delayedDirectExit struct {
	*directTestDriver
	mode atomic.Int32
}

func (d *delayedDirectExit) Inspect(ctx context.Context, id string, process domain.ProcessIdentity) (domain.ProcessState, error) {
	state, err := d.directTestDriver.Inspect(ctx, id, process)
	if state == domain.ProcessMatching || err != nil {
		return state, err
	}
	if id != d.status.ID || process.BootID != "direct-test-boot" || process.StartedAt != "test" || process.PID != process.PGID || process.PID <= 1 {
		return domain.ProcessMismatch, nil
	}
	switch d.mode.Load() {
	case 0:
		return "", domain.Unavailable
	case 1:
		return domain.ProcessMatching, nil
	case 2:
		return domain.ProcessMismatch, nil
	default:
		return domain.ProcessAbsent, nil
	}
}

func TestDirectChatReconcileVerifiesExitAndResumesQueue(t *testing.T) {
	hold := make(chan struct{})
	f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
		select {
		case <-ctx.Done():
		case <-hold:
		}
		return "已处理"
	})
	driver := &delayedDirectExit{directTestDriver: f.executor.(*directTestDriver)}
	f.executor = driver
	f.serviceConfig.MaxActive = 1
	f = restartDirectFixture(t, f)
	bot := f.documentBot(t, "待核对的助手")
	a, b := f.directChat(t, bot, "", "消息队列"), f.directChat(t, bot, "", "独立聊天")
	first := f.directSend(t, a.ID, "不要自动重放")
	req := nextRun(t, f.p)
	running := f.directState(t, a.ID, domain.RunRunning)
	reconcile := func() (domain.DirectReconcileResult, error) {
		return f.s.ReconcileDirectChat(f.ctx, a.ID, domain.DirectReconcileInput{TurnID: running.TurnID}, key("reconcile"))
	}
	if _, err := reconcile(); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatal("可核对正在执行的输入", err)
	}
	f.directSend(t, a.ID, "独立后续请求")
	f.directSend(t, b.ID, "等候空闲名额")
	close(hold)
	f.directState(t, a.ID, domain.RunUnknown)
	for _, mode := range []int32{0, 1, 2} {
		driver.mode.Store(mode)
		if _, err := reconcile(); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("未确认退出时放行，检查状态 %d，错误 %v", mode, err)
		}
	}
	select {
	case <-f.p.runs:
		t.Fatal("未确认退出时运行名额已释放")
	case <-time.After(650 * time.Millisecond):
	}
	driver.mode.Store(3)
	out, err := reconcile()
	if err != nil || out.State != domain.RunFailed {
		t.Fatal("确认进程退出后无法核对", err)
	}
	follow, other := nextRun(t, f.p), nextRun(t, f.p)
	if other.CWD == req.CWD {
		follow, other = other, follow
	}
	if follow.CWD != req.CWD || other.CWD == "" || other.CWD == req.CWD ||
		follow.SessionID == other.SessionID || follow.PromptCacheKey == other.PromptCacheKey {
		t.Fatal("核对后两个私聊未在各自的目录和会话继续")
	}
	for _, next := range []domain.RunRequest{follow, other} {
		if next.SessionID == req.SessionID || next.PromptCacheKey == req.PromptCacheKey || next.NativeSessionID != "" ||
			strings.Contains(next.Prompt, "不要自动重放") {
			t.Fatal("错误复用未核实的原生上下文或重新投递了原请求")
		}
	}
	if !strings.Contains(follow.Prompt, "独立后续请求") || strings.Contains(follow.Prompt, "等候空闲名额") ||
		!strings.Contains(other.Prompt, "等候空闲名额") || strings.Contains(other.Prompt, "独立后续请求") {
		t.Fatal("核对后未按聊天隔离排队输入")
	}
	f.directState(t, a.ID, domain.RunSucceeded)
	f.directState(t, b.ID, domain.RunSucceeded)
	if again, err := reconcile(); err != nil || again != out {
		t.Fatal("后续执行结束后原幂等请求未返回相同回执", err)
	}
	f.directNotice(t, a.ID, first.ID, first.Content)
	select {
	case <-f.p.runs:
		t.Fatal("重放已核对输入")
	default:
	}
}

func TestDirectChatQueuedFailureKeepsOriginalMessage(t *testing.T) {
	for _, failure := range []domain.RunState{domain.RunFailed, domain.RunAborted, domain.RunNotStarted} {
		t.Run(string(failure), func(t *testing.T) {
			release := make(chan struct{})
			f := newDirectFixture(t, true, func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) string {
				select {
				case <-ctx.Done():
				case <-release:
				}
				return "已收到"
			})
			driver := f.executor.(*directTestDriver)
			driver.finish = func(req domain.RunRequest, r *domain.ExecutionReceipt) error {
				if strings.Contains(req.Prompt, "第一条") && failure != domain.RunNotStarted {
					r.State, r.Reason = failure, "private-receipt-"+req.ClaimToken
				}
				return nil
			}
			chat := f.directChat(t, f.documentBot(t, "排队助手"), "", "连续发送")
			first := f.directSend(t, chat.ID, "第一条")
			req := nextRun(t, f.p)
			second := f.directSend(t, chat.ID, "第二条")
			expected := first
			if failure == domain.RunNotStarted {
				cfg := budgetConfig()
				cfg.Rates = []domain.BudgetRate{}
				if _, err := f.s.SaveBudgets(f.ctx, cfg, key("rate-changed")); err != nil {
					t.Fatal(err)
				}
				expected = second
			}
			close(release)
			if failure == domain.RunNotStarted {
				f.directState(t, chat.ID, domain.RunFailed)
			} else {
				follow := nextRun(t, f.p)
				if strings.Contains(follow.Prompt, "第一条") || !strings.Contains(follow.Prompt, "第二条") {
					t.Fatal("重放失败输入")
				}
				f.directState(t, chat.ID, domain.RunSucceeded)
			}
			f = restartDirectFixture(t, f)
			notice := f.directNotice(t, chat.ID, expected.ID, expected.Content)
			if strings.Contains(notice.Content, req.ClaimToken) {
				t.Fatal("泄漏执行令牌")
			}
			page, err := f.s.DirectHistory(f.ctx, chat.ID, domain.HistoryQuery{})
			if err != nil || len(page.Items) != 4 {
				t.Fatal("终态提示或原始消息缺失", err)
			}
			select {
			case <-f.p.runs:
				t.Fatal("平台提示启动了新轮次")
			default:
			}
		})
	}
}

type unreliableDirectBoot struct{ *directTestDriver }

func (p unreliableDirectBoot) LaunchBootID() (string, error) {
	return "indeterminate", domain.Unavailable
}

func TestDirectChatRebootKeepsUnknownUntilExplicitReview(t *testing.T) {
	for _, valid := range []bool{true, false} {
		name := "known-boot"
		if !valid {
			name = "boot-check-failed"
		}
		t.Run(name, func(t *testing.T) {
			f := newDirectFixture(t, true, nil)
			f.serviceConfig.MaxActive = 1
			bot := f.documentBot(t, "恢复核验")
			chat := f.directChat(t, bot, "", "旧会话")
			other := f.directChat(t, bot, "", "下一轮")
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			at := time.Now().UTC()
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				msg, err := tx.InsertDirectMessage(domain.Message{ID: "input", DirectChatID: chat.ID, SenderID: domain.LocalUser, SourceKind: domain.SourceUser, Content: "已接收的工作", CreatedAt: at})
				if err != nil {
					return err
				}
				if err := tx.EnqueueDirectTurn("old", msg); err != nil {
					return err
				}
				run, err := tx.DirectTurn("old")
				if err != nil {
					return err
				}
				run.SessionID, run.Generation, run.Route.ProviderID = chat.Session.ID, chat.Session.Generation, "test"
				run.State, run.ClaimToken, run.AcceptedAt = domain.RunRunning, "previous", &at
				run.Process = domain.ProcessIdentity{PID: 203, PGID: 203, StartedAt: "previous", BootID: "previous-boot"}
				return tx.UpdateDirectTurn(run, "")
			}); err != nil {
				t.Fatal(err)
			}
			if !valid {
				f.executor = unreliableDirectBoot{f.executor.(*directTestDriver)}
			}
			f = restartDirectFixture(t, f)
			unknown := f.directState(t, chat.ID, domain.RunUnknown)
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				run, err := r.DirectTurn(unknown.TurnID)
				if err != nil {
					return err
				}
				active, err := r.CountActiveDirectTurns()
				if err != nil {
					return err
				}
				if (run.ProcessExitedAt != nil) != valid || (active == 0) != valid || run.ReplyMessageID != "" || run.AcceptedAt == nil {
					t.Fatalf("启动身份和运行名额不符，已退出 %v，名额 %d", run.ProcessExitedAt != nil, active)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if valid {
				f.directSend(t, other.ID, "新请求")
				if req := nextRun(t, f.p); !strings.Contains(req.Prompt, "新请求") || strings.Contains(req.Prompt, "已接收的工作") {
					t.Fatal("主机重启后重放或串用了原输入")
				}
				f.directState(t, other.ID, domain.RunSucceeded)
			}
			result, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, domain.DirectReconcileInput{TurnID: "old"}, key("reconcile"))
			if !valid {
				if !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("主机启动身份不可核实时放行 %v", err)
				}
				return
			}
			if err != nil || result.State != domain.RunFailed || len(f.p.runs) != 0 {
				t.Fatalf("退出核对结果不符 %v", err)
			}
			f.directNotice(t, chat.ID, "input", "已接收的工作")
		})
	}
}

type parkedDirectDriver struct {
	*delayedDirectExit
}

func (d *parkedDirectDriver) ParkedSession(req domain.RunRequest, r domain.ExecutionReceipt) func() {
	if req.ClaimToken == "" || req.SingleUse || r.NativeSessionID != "native-"+string(req.SessionID) {
		return nil
	}
	return func() { d.mode.Store(3) }
}

func TestDirectDeliveryDiscardsOnlyUnconfirmedSession(t *testing.T) {
	f := newDirectFixture(t, true, func(_ context.Context, req domain.RunRequest, _ func(domain.ProviderEvent) error) string {
		if req.NativeSessionID != "" {
			return " "
		}
		return "已确认"
	})
	driver := &parkedDirectDriver{&delayedDirectExit{directTestDriver: f.executor.(*directTestDriver)}}
	driver.mode.Store(1)
	f.executor = driver
	f = restartDirectFixture(t, f)
	chat := f.directChat(t, f.documentBot(t, "校对员"), "", "确认执行")
	f.directSend(t, chat.ID, "第一轮")
	first := f.directState(t, chat.ID, domain.RunSucceeded)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.DirectTurn(first.TurnID)
		if err != nil {
			return err
		}
		if turn.ProcessExitedAt != nil || turn.AcceptedAt == nil || turn.ReplyMessageID == "" || driver.mode.Load() != 1 {
			t.Fatal("成功停放应保留进程身份和回执，不可记录进程退出")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.directSend(t, chat.ID, "下一轮")
	next := f.directState(t, chat.ID, domain.RunUnknown)
	waitFor(t, func() bool { return driver.mode.Load() == 3 })
	if _, err := f.s.ReconcileDirectChat(f.ctx, chat.ID, domain.DirectReconcileInput{TurnID: next.TurnID}, key("review")); err != nil {
		t.Fatal("无效回复仍占用暂停进程，无法核对", err)
	}
}
