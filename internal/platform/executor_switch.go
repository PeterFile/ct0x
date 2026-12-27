package platform

import (
	"context"
	"time"

	"agentworkspace/internal/domain"
)

var staleExecutorSwitch = domain.Problem{Code: domain.Conflict, Message: "原执行或切换请求已变化，请刷新任务后重试"}
var unavailableExecutor = domain.Problem{Code: domain.PreconditionFailed, Message: "目标 Agent、账号或执行节点不可用，请检查设置后重试"}

func routeModel(route domain.ExecutionRoute) domain.BotModel {
	return domain.BotModel{ProviderID: route.ProviderID, Model: route.Model, ThinkingLevel: route.ThinkingLevel}
}

func (s *Service) SwitchTaskExecutor(ctx context.Context, scope domain.Scope, id domain.ID, in domain.ExecutorSwitchInput, m domain.Mutation) (domain.ExecutorSwitch, error) {
	var signal domain.Turn
	out, err := mutateScope(ctx, s, "executor_switch:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ExecutorSwitch, error) {
		var empty domain.ExecutorSwitch
		if in.TurnID == "" || (in.Target == nil) == (in.SwitchID == "") ||
			(in.Action != domain.SwitchWait && in.Action != domain.SwitchForce && in.Action != domain.SwitchCancel) ||
			in.Action == domain.SwitchWait && in.Target == nil || in.Action == domain.SwitchCancel && in.SwitchID == "" {
			return empty, domain.Invalid
		}
		t, err := tx.Turn(in.TurnID)
		if err != nil {
			return empty, err
		}
		if t.Scope != scope || t.TaskID != id || id == "" {
			return empty, domain.Forbidden
		}
		if t.State != domain.RunRunning || t.AcceptedAt == nil || t.CancelRequestedAt != nil {
			return empty, staleExecutorSwitch
		}
		w, err := taskTargetWake(tx, t)
		if err != nil {
			return empty, err
		}
		if usesTaskLocalContext(w.Reason) || w.AttemptID == "" || w.State != domain.WakeupClaimed || w.DeliveryID != t.DeliveryID {
			return empty, domain.Forbidden
		}
		task, err := tx.Task(scope, id)
		if err != nil {
			return empty, err
		}
		a, err := tx.TurnAttempt(t.ID)
		if err != nil {
			return empty, err
		}
		if a.ID != task.ActiveAttemptID || a.ID != w.AttemptID || a.TaskID != id || a.AssignmentID != w.AssignmentID ||
			a.State != t.State || a.TaskRevision != task.Revision || a.CancelRequestedAt != nil {
			return empty, staleExecutorSwitch
		}
		x, err := tx.CurrentExecutorSwitch(w.AssignmentID)
		if err != nil {
			return empty, err
		}
		var prior domain.ExecutorSwitchStatus
		if in.SwitchID != "" {
			if x.ID != in.SwitchID || x.TurnID != t.ID || x.AttemptID != a.ID || x.Status != domain.SwitchWaiting || !x.Matches(task) {
				return empty, staleExecutorSwitch
			}
			prior = x.Status
		} else {
			if x.Pending() || x.Status == domain.SwitchReady {
				return empty, staleExecutorSwitch
			}
			x = domain.TaskExecutorSwitch{
				ExecutorSwitch: domain.ExecutorSwitch{ID: newID(), TurnID: t.ID, Target: *in.Target, Status: domain.SwitchWaiting},
				Scope:          scope, TaskID: id, TaskRevision: task.Revision, AssignmentID: w.AssignmentID, MemberID: t.MemberID,
				MandateID: task.Mandate.ID, AuthorityGeneration: task.Mandate.AuthorityGeneration, AttemptID: a.ID,
			}
			if !x.Matches(task) {
				return empty, domain.Forbidden
			}
		}
		if in.Action == domain.SwitchCancel {
			x.Status = domain.SwitchCancelled
		} else {
			if err := s.preflightExecutor(tx, &x, t, w, task, a); err != nil {
				return empty, err
			}
			if in.Action == domain.SwitchForce {
				outstanding, err := tx.ExecutorInputOutstanding(t.ID)
				if err != nil {
					return empty, err
				}
				if outstanding {
					return empty, domain.Problem{Code: domain.Conflict, Message: "请先等待插话或 CLI 提问的处理结果，再立即切换"}
				}
				if t.Process.PID <= 1 {
					return empty, domain.Problem{Code: domain.PreconditionFailed, Message: "尚未确认原进程，无法立即切换，请等待本轮结束"}
				}
				x.Status = domain.SwitchStopping
				if err := revokePublication(tx, events, scope, id); err != nil {
					return empty, err
				}
				if err := requestTurnStop(tx, events, &t, now()); err != nil {
					return empty, err
				}
				signal = t
			}
		}
		emit(events, domain.EventTask, scope, id)
		return x.ExecutorSwitch, tx.SaveExecutorSwitch(x, prior)
	})
	if err == nil && signal.ID != "" && s.signalCancellation(ctx, []domain.Turn{signal}) != nil {
		noticeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		err = s.update(noticeCtx, func(tx domain.Transaction, events *[]domain.Event) error {
			t, err := tx.Turn(signal.ID)
			if err != nil || t.ClaimToken != signal.ClaimToken || t.State != domain.RunCancelRequested {
				return err
			}
			_, err = recordTaskMessage(tx, events, scope, id, domain.Platform, domain.SourcePlatform, "停止信号未获确认，已保留当前执行。核实进程退出前不会启动新的执行。")
			return err
		})
	}
	return out, err
}

func requestTurnStop(tx domain.Transaction, events *[]domain.Event, t *domain.Turn, at time.Time) error {
	t.State, t.CancelRequestedAt, t.UpdatedAt = domain.RunCancelRequested, &at, at
	if err := tx.UpdateTurn(*t, t.ClaimToken); err != nil {
		return err
	}
	if err := updateAttempt(tx, *t); err != nil {
		return err
	}
	emit(events, domain.EventTurn, t.Scope, t.ID)
	return nil
}

func (s *Service) preflightExecutor(r domain.Reader, x *domain.TaskExecutorSwitch, t domain.Turn, w domain.Wakeup, task domain.TaskDetails, a domain.Attempt) error {
	current, err := r.TurnRoute(t.ID)
	if err != nil {
		return err
	}
	if routeModel(current) == x.Target {
		return domain.Problem{Code: domain.Invalid, Message: "目标和当前执行相同，请更改 Agent、模型或推理等级"}
	}
	node, err := s.projectExecutionNode(r, t.ProjectID)
	if err != nil {
		return unavailableExecutor
	}
	member, err := r.Member(t.Scope, t.MemberID)
	if err != nil {
		return err
	}
	prior := s.nodeProviderStatus(node, current.ProviderID)
	if prior.ID != current.ProviderID {
		return unavailableExecutor
	}
	sandboxed, err := sandboxedRoute(r, prior)
	if err != nil {
		return err
	}
	d, err := s.executorRoute(r, node, member, w, x, now())
	if err != nil {
		return err
	}
	if d.blocked != nil {
		return d.blocked
	}
	if (sandboxed && !x.Binding.Sandboxed) || supportsNativeScope(node.Transport, current.ProviderID) && !x.Binding.NativeScope ||
		a.Worktree != nil && supportsWorktreeVolume(node.Transport, current.ProviderID) != x.Binding.Volume ||
		prior.Capabilities.Workspace && !x.Binding.Workspace || (len(member.Tools) != 0 || s.supportsMCPTools(prior)) && !x.Binding.Tools {
		return domain.Problem{Code: domain.Forbidden, Message: "目标 Agent 无法保留当前沙箱、工作树或工具能力"}
	}
	if len(task.RepositoryIDs) != len(a.RepositoryWorktrees) {
		return staleExecutorSwitch
	}
	if len(a.RepositoryWorktrees) > 0 {
		if err := s.checkRepositoryDriver(node, x.Target.ProviderID); err != nil {
			return err
		}
		for i, tree := range a.RepositoryWorktrees {
			if task.RepositoryIDs[i] != tree.RepositoryID {
				return staleExecutorSwitch
			}
			state, err := readWorktreeReview(r, t.ProjectID, tree.ID)
			if err != nil {
				return err
			}
			if state.attempt.ID != a.ID || state.turn.ID != t.ID || state.repository == nil || state.attempt.Worktree.State != domain.WorktreeActive {
				return staleExecutorSwitch
			}
		}
	}
	activity, err := r.RootBudgetActivity(t.Scope, t.DeliveryID)
	if err != nil {
		return err
	}
	usage, err := r.RootBudgetUsage(t.Scope, activity.RootMessageID, "", "", now())
	if err != nil {
		return err
	}
	p, err := policy(r, t.Scope)
	if err != nil {
		return err
	}
	stop, err := runBudgetStop(r, activity, domain.Wakeup{TaskID: t.TaskID, Reason: "execution_switch"}, usage, discussionPolicy(p))
	if err != nil {
		return err
	}
	if stop.stopped() {
		return domain.Problem{Code: domain.Conflict, Message: stop.reason}
	}
	return nil
}

func (s *Service) checkExecutorBinding(r domain.Reader, node *executionNode, member domain.Member, x *domain.TaskExecutorSwitch) error {
	target := x.Target
	status := s.nodeProviderStatus(node, target.ProviderID)
	if target.ProviderID == "" || status.ID != target.ProviderID || !routeModelSupported(status, target.Model, target.ThinkingLevel) ||
		target.Model != "" && !knownModel(status, target.Model, target.ThinkingLevel) {
		return domain.Problem{Code: domain.Invalid, Message: "请选择当前节点支持的 Agent、模型和推理等级"}
	}
	if member.AssignedAccount.AccountID != "" && target.ProviderID != member.ProviderID {
		return domain.Problem{Code: domain.Forbidden, Message: "负责人已固定账号，无法切换到其他 Agent"}
	}
	member.ProviderID, member.Model, member.ThinkingLevel = target.ProviderID, target.Model, target.ThinkingLevel
	route, err := s.executionRoute(r, node, member)
	if err != nil {
		return err
	}
	if route.AccountID != "" {
		_, ok, err := s.usableRoute(r, node, member, route)
		if err != nil {
			return err
		}
		if !ok {
			return unavailableExecutor
		}
		status.Account = domain.AccountNotRequired
	}
	if !canScheduleMemberOn(node.Transport, status, target.Model) {
		return unavailableExecutor
	}
	sandboxed, err := sandboxedRoute(r, status)
	if err != nil {
		return err
	}
	binding := domain.ExecutorBinding{NodeID: node.ID, Driver: status.Selection(), AccountID: route.AccountID, AccountRevision: route.AccountRevision,
		Workspace: status.Capabilities.Workspace, Tools: s.supportsMCPTools(status), Sandboxed: sandboxed, NativeScope: supportsNativeScope(node.Transport, target.ProviderID), Volume: supportsWorktreeVolume(node.Transport, target.ProviderID)}
	if x.Binding.NodeID != "" && x.Binding != binding {
		return unavailableExecutor
	}
	x.Binding = binding
	return nil
}

func (s *Service) executorRoute(r domain.Reader, node *executionNode, member domain.Member, w domain.Wakeup, x *domain.TaskExecutorSwitch, at time.Time) (routeDecision, error) {
	d := routeDecision{route: x.Route()}
	if err := s.checkExecutorBinding(r, node, member, x); err != nil {
		return d, err
	}
	d.route = x.Route()
	target, route := x.Target, d.route
	limitWake := w.ID
	if x.Status == domain.SwitchReady && w.ID == x.WakeupID && w.DeliveryID == x.DeliveryID && w.RetryOfTurnID != "" && w.AttemptID != "" {
		attempt, err := r.Attempt(w.ProjectID, w.AttemptID)
		if err != nil {
			return d, err
		}
		if attempt.ActorID == domain.LocalUser {
			limitWake = ""
		}
	}
	unavailable, err := s.routeUnavailable(r, route, limitWake, at, true)
	if err != nil {
		return d, err
	}
	if unavailable {
		return d, domain.Problem{Code: domain.Conflict, Message: "目标账号或模型额度不足，未切换执行"}
	}
	report, err := ExecutionBudget(r, domain.Turn{Scope: w.Scope, TaskID: w.TaskID, MemberID: member.ID, CreatedAt: at})
	if err != nil {
		return d, err
	}
	d.budget = &report
	if selection, ok := modelPolicy(report.Selections, member.ID, target.ProviderID); ok {
		for _, candidate := range selection.Options {
			if candidate.Model == target.Model && candidate.Subscription {
				quota, err := s.quotaSnapshot(r, route.ProviderID, route.AccountID, route.AccountRevision)
				if err != nil {
					return d, err
				}
				if !s.nodeProviderStatus(node, target.ProviderID).Capabilities.SubscriptionModels || !subscriptionAvailable(quota, at) {
					return d, domain.Problem{Code: domain.Conflict, Message: "无法确认目标模型的订阅额度，未切换执行"}
				}
				d.subscription = true
			}
		}
	}
	if len(report.Limits) > 0 && !d.subscription {
		_, d.blocked = EstimateBudget(report, target.ProviderID, target.Model)
	}
	return d, nil
}
