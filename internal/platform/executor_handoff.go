package platform

import (
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func settleExecutorSwitch(tx domain.Transaction, events *[]domain.Event, t domain.Turn, w domain.Wakeup) error {
	if w.AssignmentID == "" || w.AttemptID == "" {
		return nil
	}
	x, err := tx.CurrentExecutorSwitch(w.AssignmentID)
	if err != nil {
		return err
	}
	if x.Status == domain.SwitchReady && x.WakeupID == w.ID && t.AcceptedAt == nil && t.State != domain.RunNotStarted {
		x.Status = domain.SwitchFailed
		if _, err := recordTaskMessage(tx, events, t.Scope, t.TaskID, domain.Platform, domain.SourcePlatform, "目标执行未确认接收，切换已停止。请核对运行记录和原工作树。"); err != nil {
			return err
		}
		return tx.SaveExecutorSwitch(x, domain.SwitchReady)
	}
	if !x.Pending() || x.TurnID != t.ID || x.AttemptID != w.AttemptID {
		return nil
	}
	prior := x.Status
	emit(events, domain.EventTask, t.Scope, t.TaskID)
	task, err := tx.Task(t.Scope, t.TaskID)
	if err != nil {
		return err
	}
	if !x.Matches(task) || task.ActiveAttemptID != x.AttemptID || (t.CancelRequestedAt != nil) != (prior == domain.SwitchStopping) {
		x.Status = domain.SwitchCancelled
		return tx.SaveExecutorSwitch(x, prior)
	}
	fail := func(reason string) error {
		x.Status = domain.SwitchFailed
		if _, err := recordTaskMessage(tx, events, t.Scope, t.TaskID, domain.Platform, domain.SourcePlatform, reason); err != nil {
			return err
		}
		return tx.SaveExecutorSwitch(x, prior)
	}
	if t.AcceptedAt == nil || t.Receipt == nil || t.Receipt.State != t.State || t.Receipt.FinishedAt == nil ||
		(t.State != domain.RunSucceeded && !(t.State == domain.RunAborted && prior == domain.SwitchStopping)) {
		return fail("原执行未正常结束或退出尚未确认，未切换 Agent。请核对运行记录和未完成的工作。")
	}
	a, err := tx.TurnAttempt(t.ID)
	if err != nil {
		return err
	}
	if len(task.RepositoryIDs) > 0 {
		if !repositoryReceipt(t.Receipt) {
			return fail("未能核实原执行的系统沙箱回执，工作树已保留，未切换 Agent。")
		}
		if err := requireRepositorySeals(tx, task.Task, a); err != nil {
			if !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.NotFound) {
				return err
			}
			return fail("未能核实全部仓库的封存，工作树已保留，未切换 Agent。")
		}
	} else if a.Worktree != nil {
		seal, err := tx.WorktreeSeal(t.ProjectID, a.ID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if seal.Revision == "" {
			return fail("无法核实原工作树封存，未切换 Agent。已保留原工作树，请先核对文件变化。")
		}
	}
	p, err := taskAuthority(tx, t.Scope, task)
	if err != nil && !staleMessageRoute(err) {
		return err
	}
	if err != nil || !policyWorkerAllowed(p, x.MemberID) {
		return fail("任务授权已变化，未切换 Agent。请核对负责人和授权。")
	}
	pending, err := tx.ExecutorSwitchInputPending(x)
	if err != nil {
		return err
	}
	if !pending && prior == domain.SwitchWaiting {
		outcome, err := tx.OwnerOutcome(a)
		if err != nil {
			return err
		}
		if outcome == domain.TaskCompleted {
			x.Status = domain.SwitchCancelled
			return tx.SaveExecutorSwitch(x, prior)
		}
	}
	if !pending {
		x.WakeupID = newID()
		stop, err := enqueueTaskFollowup(tx, events, t, task, discussionPolicy(p), x.WakeupID, "execution_switch", "执行方式已重新指定，请接续本任务尚未完成的工作。")
		if err != nil {
			return err
		}
		if stop.stopped() {
			return fail("未切换 Agent。" + stop.reason)
		}
	}
	if err := revokePublication(tx, events, t.Scope, t.TaskID); err != nil {
		return err
	}
	x.Status = domain.SwitchReady
	return tx.SaveExecutorSwitch(x, prior)
}

func (s *Service) chooseTaskExecutor(r domain.Reader, node *executionNode, member domain.Member, w domain.Wakeup, task domain.TaskDetails, at time.Time) (routeDecision, *domain.TaskExecutorSwitch, error) {
	var x domain.TaskExecutorSwitch
	if task.Assignment != nil && task.Assignment.MemberID == member.ID {
		var err error
		x, err = r.CurrentExecutorSwitch(w.AssignmentID)
		if err != nil {
			return routeDecision{}, nil, err
		}
	}
	if x.ID == "" {
		if w.Reason == "execution_switch" {
			return routeDecision{}, nil, staleExecutorSwitch
		}
		d, err := s.selectRoute(r, node, member, w, at)
		return d, nil, err
	}
	retry := w.RetryOfTurnID != "" && w.ID == x.WakeupID && w.DeliveryID == x.DeliveryID
	if !x.Matches(task) || x.Pending() || x.Binding.NodeID != node.ID || x.Status == domain.SwitchReady && x.AttemptID != task.ActiveAttemptID && !retry ||
		w.Reason == "execution_switch" && x.WakeupID != w.ID {
		return routeDecision{route: x.Route(), blocked: staleExecutorSwitch}, &x, nil
	}
	if x.Status == domain.SwitchReady && w.Reason != "execution_switch" && w.Reason != "task_input" && w.Reason != "decision_answer" && w.Reason != "delegation_report" && w.Reason != "task_resume" {
		return routeDecision{}, nil, staleExecutorSwitch
	}
	p, err := taskAuthority(r, w.Scope, task)
	if err != nil {
		return routeDecision{}, nil, err
	}
	if !policyWorkerAllowed(p, member.ID) {
		return routeDecision{route: x.Route(), blocked: domain.Forbidden}, &x, nil
	}
	d, err := s.executorRoute(r, node, member, w, &x, at)
	if staleMessageRoute(err) {
		d.blocked = err
		return d, &x, nil
	}
	return d, &x, err
}

func bindTaskExecutor(tx domain.Transaction, events *[]domain.Event, x *domain.TaskExecutorSwitch, w domain.Wakeup) error {
	if x.WakeupID != "" && w.ID != x.WakeupID {
		queued, err := tx.Wakeup(x.WakeupID)
		if err != nil {
			return err
		}
		if queued.Scope != w.Scope || queued.MemberID != w.MemberID || queued.AssignmentID != w.AssignmentID || queued.TaskID != w.TaskID ||
			queued.Reason != "execution_switch" || queued.State != domain.WakeupPending {
			return staleExecutorSwitch
		}
		if err := suppressWake(tx, events, queued); err != nil {
			return err
		}
	}
	x.WakeupID, x.DeliveryID = w.ID, w.DeliveryID
	return tx.SaveExecutorSwitch(*x, domain.SwitchReady)
}

func executorHandoff(r domain.Reader, job run) (*contextpack.ExecutorHandoff, error) {
	x := job.executor
	if x == nil || x.WakeupID != job.wakeup.ID {
		return nil, nil
	}
	source, err := r.Turn(x.TurnID)
	if err != nil {
		return nil, err
	}
	if source.Receipt == nil {
		return nil, staleExecutorSwitch
	}
	prior, err := r.PreviousExecutorTurns(*x)
	if err != nil {
		return nil, err
	}
	const toolLimit = 16
	info := &contextpack.ExecutorHandoff{AttemptID: x.AttemptID, ExecutorProgress: executorProgress(source, toolLimit)}
	remaining := toolLimit - len(info.Tools)
	for i, turn := range prior {
		if i == 3 {
			info.Cropped = true
			break
		}
		if turn.Scope != source.Scope || turn.MemberID != source.MemberID || turn.TaskID != source.TaskID || turn.Receipt == nil {
			return nil, staleExecutorSwitch
		}
		progress := executorProgress(turn, remaining)
		info.Earlier = append(info.Earlier, progress)
		remaining -= len(progress.Tools)
	}
	return info, nil
}

func executorProgress(source domain.Turn, limit int) contextpack.ExecutorProgress {
	info := contextpack.ExecutorProgress{TurnID: source.ID, State: source.State, Cropped: source.Receipt.ToolsCropped}
	tools := source.Receipt.Tools
	if len(tools) > limit {
		tools = tools[len(tools)-limit:]
		info.Cropped = true
	}
	excerpt := func(text string, n int) string {
		if strings.Contains(text, "://") || strings.Contains(text, source.ClaimToken) ||
			source.AcceptedNativeID != "" && strings.Contains(text, source.AcceptedNativeID) {
			info.Cropped = true
			return ""
		}
		text = domain.RedactInlineSecrets(text)
		if len(text) > n {
			info.Cropped = true
			return textExcerpt(text, n)
		}
		return text
	}
	if source.State == domain.RunSucceeded && source.CancelRequestedAt == nil && source.Receipt.State == domain.RunSucceeded {
		info.Result = excerpt(source.Receipt.Text, 2048)
	}
	for _, tool := range tools {
		if !tool.Operation.Valid() {
			tool.Operation = ""
		}
		tool.Name = excerpt(tool.Name, 80)
		tool.Summary = excerpt(tool.Summary, 180)
		tool.Detail = excerpt(tool.Detail, 512)
		tool.Error = excerpt(tool.Error, 180)
		info.Tools = append(info.Tools, tool)
	}
	return info
}

func verifyExecutorSwitch(r domain.Reader, job run) error {
	if job.executor == nil {
		return nil
	}
	x := job.executor
	task, err := r.Task(job.turn.Scope, job.turn.TaskID)
	if err != nil {
		return err
	}
	if !x.Matches(task) || task.ActiveAttemptID != job.attempt.ID || x.Route() != job.route || x.Binding.NodeID != job.node.ID {
		return staleExecutorSwitch
	}
	if x.WakeupID == job.wakeup.ID {
		match, err := r.ExecutorSwitchMatches(*x, job.wakeup)
		if err != nil {
			return err
		}
		if !match {
			return staleExecutorSwitch
		}
	}
	return nil
}

func verifyAttemptActor(r domain.Reader, a domain.Attempt, w domain.Wakeup) error {
	if a.ActorID == w.MemberID || (a.ActorID == domain.LocalUser && w.Reason == "start_attempt") {
		return nil
	}
	if a.ActorID == domain.LocalUser {
		retry, err := r.ExecutorSwitchRetry(a, w)
		if err != nil || retry {
			return err
		}
	}
	return domain.PreconditionFailed
}
