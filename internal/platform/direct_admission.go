package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type directAdmission struct {
	relay *domain.BotRelay
	directTarget
	status          domain.ProviderStatus
	route           domain.ExecutionRoute
	boot            string
	repository      domain.ProjectRepository
	checkout        workspacefs.BranchCheckout
	browserQuestion bool
}

func (s *Service) directAdmission(ctx context.Context, r domain.Reader, c domain.DirectChat, turn domain.ID, files bool) (a directAdmission, err error) {
	return s.directAdmissionFor(ctx, r, c, turn, files, false)
}

func (s *Service) directAdmissionFor(ctx context.Context, r domain.Reader, c domain.DirectChat, turn domain.ID, files, relayFile bool) (a directAdmission, err error) {
	a.directTarget, err = s.directTarget(r, c.DirectChatInput)
	if err != nil {
		return a, err
	}
	if a.bot.WorkspaceID != c.WorkspaceID || a.node.ID != c.NodeID {
		return a, domain.Forbidden
	}
	if c.Branch != nil && c.Branch.Model != nil {
		a.bot.BotModel = *c.Branch.Model
	}
	status := s.providerStatus(a.bot.ProviderID)
	caps := status.Capabilities
	gated, ok := a.node.Transport.(domain.GatedLaunchProvider)
	if !ok || !caps.GatedLaunch || !gated.GatesLaunch(status.ID) || !status.Selection().Bound() ||
		status.BoundaryEnforcement != domain.BoundaryEnforced || s.nodeLaunchBootID(a.node) == "" ||
		caps.Direct == caps.OrdinaryKernel {
		return a, domain.Problem{Code: domain.Unavailable, Message: "当前 Agent 无法核验启动身份或私聊执行边界，请重新检测或切换 Agent"}
	}
	if !caps.Workspace && (c.ProjectID != "" || files) {
		return a, domain.Problem{Code: domain.Conflict, Message: "当前 Agent 不支持项目或附件所需的工作目录"}
	}
	kernel, hasKernel := a.node.Transport.(domain.OrdinaryKernelProvider)
	if caps.OrdinaryKernel != (hasKernel && kernel.OrdinaryKernelRun(status.ID)) {
		return a, domain.PreconditionFailed
	}
	if !caps.OrdinaryKernel {
		sandbox, err := sandboxedRoute(r, status)
		if err != nil {
			return a, err
		}
		if sandbox || c.Session.Sandboxed {
			return a, domain.Problem{Code: domain.Conflict, Message: "私聊无法维持原有的沙箱保护"}
		}
	}
	route := domain.ExecutionRoute{ProviderID: a.bot.ProviderID, Model: a.bot.Model, ThinkingLevel: a.bot.ThinkingLevel}
	route, err = s.resolveExecutionRoute(r, a.node, route, "")
	if err != nil {
		return a, err
	}
	if c.Handoff {
		h, err := r.DeliveryHandoff(turn)
		if err != nil {
			return a, err
		}
		plan, err := r.RelayForHandoff(h.SourceChatID, h.ID)
		if err == nil {
			index := len(plan.Dispatches) - 1
			if index < 0 || index >= len(plan.Tasks) || plan.Dispatches[index].ProgressID != h.ID {
				return a, staleRelay
			}
			relayFile = plan.Tasks[index].Output != ""
			a.relay = &plan
		} else if !errors.Is(err, domain.NotFound) {
			return a, err
		}
	}
	if relayFile {
		if files || c.Branch != nil || checkRelayFileDriver(a.node.Transport, status, route) != nil {
			return a, domain.Problem{Code: domain.Invalid, Message: "文件接力需要为每位收件人选择支持独立工作目录的本机离线执行器"}
		}
	}
	if route.AccountID != "" {
		account, err := r.ProviderAccount(route.AccountID)
		if err != nil {
			return a, err
		}
		if !caps.Accounts || !s.accountStatus(ctx, account).AuthPresent {
			return a, domain.Problem{Code: domain.PreconditionFailed, Message: "默认账号不可用，请检查该账号的登录状态"}
		}
		assigned := s.assignedStatus(a.node, status.ID, domain.AccountPolicy{AccountID: route.AccountID})
		if assigned.Selection() != status.Selection() || assigned.Capabilities != caps {
			return a, domain.PreconditionFailed
		}
		status.Account = assigned.Account
	}
	if !canScheduleMemberOn(a.node.Transport, status, route.Model) {
		return a, domain.Problem{Code: domain.PreconditionFailed, Message: "请检查 Bot 的 Agent、登录状态、模型和思考等级"}
	}
	if !routeModelSupported(status, route.Model, route.ThinkingLevel) {
		return a, domain.Problem{Code: domain.PreconditionFailed, Message: "模型或推理等级已不可用，请重新选择。"}
	}
	limited, err := s.routeUnavailable(r, route, turn, now(), true)
	if err != nil {
		return a, err
	}
	if limited {
		return a, domain.Problem{Code: domain.Conflict, Message: "当前账号不可用或额度不足，请核对账号状态或等待额度重置"}
	}
	a.status, a.route, a.boot = status, route, gatedLaunchBootPrefix+s.nodeLaunchBootID(a.node)
	if c.Handoff {
		err = s.authorizeDelivery(ctx, r, c, turn, &a)
		return a, err
	}
	if c.Branch != nil && c.Branch.Worktree != nil {
		err = s.admitBranchWorktree(ctx, r, c, &a)
	}
	return a, err
}

type directQuote struct {
	rate     domain.BudgetRate
	amount   int64
	revision int64
}

func directBudget(r domain.Reader, project domain.ID, route domain.ExecutionRoute, at time.Time) (quote directQuote, err error) {
	report, err := ExecutionBudget(r, domain.Turn{Scope: domain.Scope{ProjectID: project}, CreatedAt: at})
	if err != nil {
		return quote, err
	}
	quote.revision = report.Revision
	if len(report.Limits) > 0 {
		quote.rate, quote.amount, err = budgetQuote(report, route.ProviderID, route.Model)
	}
	return quote, err
}

type directJob struct {
	directAdmission
	chat           domain.DirectChat
	turn           domain.DirectTurn
	files          []domain.Attachment
	budgetRevision int64
}

func (s *Service) scheduleDirect(ctx context.Context) {
	ids, err := view(ctx, s, func(r domain.Reader) ([]domain.ID, error) { return r.DirectQueue() })
	if err != nil {
		return
	}
	for _, id := range ids {
		job, err := s.claimDirect(ctx, id)
		if ctx.Err() != nil || errors.Is(err, domain.Unavailable) {
			return
		}
		if err != nil {
			if !errors.Is(err, domain.Conflict) {
				slog.Warn("私聊执行认领失败", "turn_id", id)
			}
			continue
		}
		if job.turn.State == domain.RunStarting {
			s.wg.Go(func() { s.executeDirect(ctx, job) })
		}
	}
}

func (s *Service) claimDirect(ctx context.Context, id domain.ID) (job directJob, err error) {
	s.executionAdmission.Lock()
	defer s.executionAdmission.Unlock()
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		active, err := tx.ActiveTurns()
		if err != nil {
			return err
		}
		if err := s.checkRunCapacity(tx, occupiedSlots(active)); err != nil {
			return err
		}
		t, err := tx.DirectTurn(id)
		if err != nil {
			return err
		}
		if t.State != domain.DirectQueued {
			return domain.Conflict
		}
		c, err := s.activeDirectChat(tx, t.ChatID)
		if err != nil {
			if !errors.Is(err, domain.NotFound) && !errors.Is(err, domain.Forbidden) {
				return err
			}
			t.State, t.Reason, t.UpdatedAt = domain.RunNotStarted, "私聊授权已失效", now()
			return updateDirectOutcome(tx, t)
		}
		if c.Handoff && t.BrowserRead != nil {
			return failDirectClaim(tx, events, t, domain.Forbidden)
		}
		job.chat = c
		job.files, err = tx.DirectMessageFiles(c.ID, t.MessageID)
		if err != nil {
			return err
		}
		job.directAdmission, err = s.directAdmission(ctx, tx, c, t.ID, len(job.files) > 0)
		if err != nil {
			return failDirectClaim(tx, events, t, err)
		}
		if g := t.Greeting; g != nil && (!g.BotVersion.Equal(job.bot.UpdatedAt) || c.Handoff || c.Branch != nil || c.ProjectID != "" ||
			t.BrowserRead != nil || t.Origin != "" || len(job.files) > 0) {
			return failDirectClaim(tx, events, t, domain.PreconditionFailed)
		}
		t.Route, t.SessionID, t.Generation = job.route, c.Session.ID, c.Session.Generation
		t.CreatedAt = now()
		quote, err := directBudget(tx, c.ProjectID, job.route, t.CreatedAt)
		if err != nil {
			return failDirectClaim(tx, events, t, err)
		}
		job.budgetRevision = quote.revision
		if quote.rate.ProviderID != "" {
			if err := tx.ReserveBudget(t.Turn, quote.rate, quote.amount); err != nil {
				return err
			}
		}
		if job.status.Capabilities.OrdinaryKernel && !c.Session.Sandboxed {
			job.chat.Session.Sandboxed = true
			if err := tx.SaveDirectSession(c.ID, c.Session, job.chat.Session); err != nil {
				return err
			}
		}
		t.ClaimToken, t.Process.BootID, t.State, t.UpdatedAt = string(newID()), job.boot, domain.RunStarting, t.CreatedAt
		job.turn = t
		emit(events, domain.EventDirectChat, domain.Scope{}, c.ID)
		return tx.UpdateDirectTurn(t, "")
	})
	return job, err
}

func failDirectClaim(tx domain.Transaction, events *[]domain.Event, t domain.DirectTurn, cause error) error {
	t.State, t.Reason, t.UpdatedAt = domain.RunNotStarted, "未能启动私聊，请检查 Agent 和当前项目", now()
	var problem domain.Problem
	if errors.As(cause, &problem) {
		t.Reason = problem.Message
	}
	return saveDirectOutcome(tx, events, t)
}

func (j directJob) current(r domain.Reader) (domain.DirectTurn, error) {
	t, err := r.DirectTurn(j.turn.ID)
	if err != nil {
		return t, err
	}
	if j.chat.Handoff && (t.BrowserRead != nil || j.turn.BrowserRead != nil) ||
		t.ClaimToken != j.turn.ClaimToken || t.ChatID != j.chat.ID || t.ProjectID != j.chat.ProjectID || t.Origin != j.turn.Origin ||
		t.SessionID != j.turn.SessionID || t.Generation != j.turn.Generation || t.Route != j.route ||
		t.ContextThrough != j.turn.ContextThrough || t.MessageID != j.turn.MessageID ||
		t.State != domain.RunStarting && t.State != domain.RunRunning {
		return t, domain.PreconditionFailed
	}
	return t, nil
}

func (s *Service) currentDirectAdmission(ctx context.Context, r domain.Reader, j directJob) (directAdmission, error) {
	c, err := s.activeDirectChat(r, j.chat.ID)
	if err != nil {
		return directAdmission{}, err
	}
	if c.Session != j.chat.Session || directRef(c) != directRef(j.chat) || !j.sameBranchWorktree(c) {
		return directAdmission{}, domain.PreconditionFailed
	}
	a, err := s.directAdmission(ctx, r, c, j.turn.ID, len(j.files) > 0)
	if err != nil {
		return directAdmission{}, err
	}
	if a.route != j.route || a.boot != j.boot || a.checkout != j.checkout || a.status.Selection() != j.status.Selection() ||
		a.status.Capabilities != j.status.Capabilities || a.status.Connection.ConnectionEvidence != j.status.Connection.ConnectionEvidence ||
		a.project.RootResourceKey != j.project.RootResourceKey || a.project.Name != j.project.Name || !a.bot.UpdatedAt.Equal(j.bot.UpdatedAt) {
		return directAdmission{}, domain.PreconditionFailed
	}
	budget, err := r.BudgetConfig()
	if err != nil {
		return directAdmission{}, err
	}
	if budget.Revision != j.budgetRevision {
		return directAdmission{}, domain.PreconditionFailed
	}
	return a, nil
}
