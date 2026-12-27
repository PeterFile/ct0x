package platform

import (
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

const (
	publicationNoTarget = "请在要发布的任务中提出请求。工作台无法确定这次要发布的工作树。"
	publicationNoTree   = "本次任务没有可核对的已封存工作树，未自动发布。"
	publicationRevoked  = "已撤销此前的自动发布请求。已写入远端的内容不会回退，请查看发布记录。"
	publicationStale    = "原发布请求对应的执行、任务授权或仓库已变化，未继续自动发布。"
)

func publicationNotice(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.ID, body string) error {
	if task == "" {
		_, err := recordMessage(tx, events, scope, domain.Platform, domain.SourcePlatform, body)
		return err
	}
	message, err := recordTaskMessage(tx, events, scope, task, domain.Platform, domain.SourcePlatform, body)
	if err != nil {
		return err
	}
	emit(events, domain.EventTask, scope, task)
	return linkTaskMessage(tx, scope, task, message.ID, domain.Platform, "publication")
}

func savePublicationRequest(tx domain.Transaction, q *domain.PublicationRequest) error {
	q.Version++
	return tx.SavePublicationRequest(*q)
}

func settlePublicationRequest(tx domain.Transaction, events *[]domain.Event, q domain.PublicationRequest, result string) error {
	q.State, q.Result = domain.PublicationSettled, result
	if err := savePublicationRequest(tx, &q); err != nil {
		return err
	}
	return publicationNotice(tx, events, q.Scope, q.TaskID, result)
}

func revokePublication(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.ID) error {
	return (publicationPrompt{}).revokeTask(tx, events, scope, task)
}

func (p publicationPrompt) revokeTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.ID) error {
	q, err := tx.ActivePublicationRequest(scope, task)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.revokeRequest(tx, events, q)
}

func (p publicationPrompt) revokeRequest(tx domain.Transaction, events *[]domain.Event, q domain.PublicationRequest) error {
	if !p.Revoke || p.Repository == "" && !p.AmbiguousRepository {
		return settlePublicationRequest(tx, events, q, publicationRevoked)
	}
	match := -1
	for i, target := range q.Targets {
		if !p.matchesRepository(target.Name) {
			continue
		}
		if match != -1 {
			match = -1
			break
		}
		match = i
	}
	if p.AmbiguousRepository || match < 0 {
		return settlePublicationRequest(tx, events, q, "无法唯一确定仓库，已撤销本次请求中尚未执行的全部发布操作。已写入远端的内容不会回退。")
	}
	target := &q.Targets[match]
	if target.Result != "" {
		return publicationNotice(tx, events, q.Scope, q.TaskID, publicationText(target.Name)+"：没有待处理的自动发布。已写入远端的内容不会回退。")
	}
	target.Revoked = true
	target.Result = publicationRevoked
	return finishPublicationTarget(tx, events, q, match)
}

func (p publicationPrompt) record(tx domain.Transaction, events *[]domain.Event, source domain.Message, taskID domain.ID, kind domain.PublicationSource) error {
	if !p.Requested() {
		return nil
	}
	if taskID != "" {
		if err := p.revokeTask(tx, events, source.Scope, taskID); err != nil {
			return err
		}
	}
	if p.Reason != "" {
		return publicationNotice(tx, events, source.Scope, taskID, p.Reason)
	}
	if p.Action == "" {
		return nil
	}
	if !localRouteTextInScope(source.Scope, source) || source.WorkHold || p.taskID != taskID && p.taskID != "" {
		return publicationNotice(tx, events, source.Scope, taskID, publicationStale)
	}
	q := domain.PublicationRequest{PublicationAuthority: domain.PublicationAuthority{Scope: source.Scope, SourceMessageID: source.ID, SourceHash: publicationSourceHash(source.Content, p.constraint),
		Source: kind, TaskID: taskID, Action: p.Action, Selected: p.selected, State: domain.PublicationWaiting}, Targets: p.targets}
	if p.Repository != "" && len(q.Targets) == 1 {
		q.NamedRepositoryID = q.Targets[0].RepositoryID
	}
	if taskID == "" {
		return savePublicationRequest(tx, &q)
	}
	return bindPublicationTask(tx, events, q)
}

func bindPublicationTask(tx domain.Transaction, events *[]domain.Event, q domain.PublicationRequest) error {
	task, err := tx.Task(q.Scope, q.TaskID)
	if err != nil {
		return err
	}
	if !publicationSelectionMatches(task.Task, q) || task.Mandate == nil || task.PauseState != "" || task.Status != domain.TaskCompleted && task.Status != domain.TaskOpen {
		return publicationNotice(tx, events, q.Scope, q.TaskID, publicationStale)
	}
	q.TaskRevision, q.MandateID, q.Generation = task.Revision, task.Mandate.ID, task.Mandate.AuthorityGeneration
	if task.Status == domain.TaskCompleted {
		a, err := tx.Attempt(q.ProjectID, task.CompletedAttemptID)
		if err != nil {
			return err
		}
		q.AssignmentID, q.AttemptID, q.TurnID = a.AssignmentID, a.ID, a.TurnID
		return readyPublicationRequest(tx, events, q, task.Task, a)
	}
	if task.Assignment == nil {
		return publicationNotice(tx, events, q.Scope, q.TaskID, publicationStale)
	}
	q.AssignmentID = task.Assignment.ID
	return savePublicationRequest(tx, &q)
}

func bindPublicationRun(tx domain.Transaction, events *[]domain.Event, a domain.Attempt, trigger domain.ID, w domain.Wakeup, previous domain.ID) error {
	q, err := tx.ActivePublicationRequest(w.Scope, a.TaskID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if q.State != domain.PublicationWaiting || q.TaskRevision != a.TaskRevision || q.AssignmentID != a.AssignmentID || w.RetryOfTurnID != "" || w.RetryCount != 0 {
		return settlePublicationRequest(tx, events, q, publicationStale)
	}
	if q.AttemptID == "" {
		if q.Source == domain.PublicationInitial {
			if w.Reason != "authorized_work" && w.Reason != "start_attempt" {
				return settlePublicationRequest(tx, events, q, publicationStale)
			}
		} else if trigger != q.SourceMessageID {
			return nil
		}
	} else {
		if q.AttemptID != previous {
			return settlePublicationRequest(tx, events, q, publicationStale)
		}
		prior, err := tx.Attempt(q.ProjectID, previous)
		if err != nil {
			return err
		}
		if prior.State != domain.RunSucceeded || prior.CancelRequestedAt != nil || prior.TurnID != q.TurnID {
			return settlePublicationRequest(tx, events, q, publicationStale)
		}
	}
	q.AttemptID, q.TurnID = a.ID, a.TurnID
	return savePublicationRequest(tx, &q)
}

func acceptPublicationInput(tx domain.Transaction, scope domain.Scope, message, turn domain.ID) error {
	q, err := tx.PublicationRequest(scope, message)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if q.State != domain.PublicationWaiting || q.Source != domain.PublicationFollowup || q.InputTurnID != "" {
		return nil
	}
	a, err := tx.TurnAttempt(turn)
	if err != nil {
		return err
	}
	if q.TaskID != a.TaskID || q.AssignmentID != a.AssignmentID || q.TaskRevision != a.TaskRevision || q.AttemptID != "" && q.AttemptID != a.ID {
		return nil
	}
	q.AttemptID, q.TurnID, q.InputTurnID = a.ID, turn, turn
	return savePublicationRequest(tx, &q)
}

func completePublicationRequest(tx domain.Transaction, events *[]domain.Event, task domain.Task, owner domain.Attempt) error {
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	q, err := tx.ActivePublicationRequest(scope, task.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return readyPublicationRequest(tx, events, q, task, owner)
}

func readyPublicationRequest(tx domain.Transaction, events *[]domain.Event, q domain.PublicationRequest, task domain.Task, owner domain.Attempt) error {
	if q.AttemptID != owner.ID || q.TurnID != owner.TurnID || owner.AssignmentID != q.AssignmentID || task.Revision != q.TaskRevision ||
		task.CompletedAttemptID != owner.ID || q.Source == domain.PublicationFollowup && q.InputTurnID == "" {
		return settlePublicationRequest(tx, events, q, publicationStale)
	}
	if owner.Worktree == nil {
		return settlePublicationRequest(tx, events, q, publicationNoTree)
	}

	if !publicationSelectionMatches(task, q) || q.Selected && requireRepositorySeals(tx, task, owner) != nil {
		return settlePublicationRequest(tx, events, q, publicationStale)
	}
	pending := false
	for i := range q.Targets {
		target := &q.Targets[i]
		if target.Result != "" {
			continue
		}
		target.Result = bindPublicationTree(tx, owner, target, q.Selected)
		if target.Result == "" {
			pending = true
		}
	}
	for _, target := range q.Targets {
		if target.Result != "" && !target.Revoked {
			if err := publicationNotice(tx, events, q.Scope, q.TaskID, publicationText(target.Name)+"："+target.Result); err != nil {
				return err
			}
		}
	}
	if !pending {
		q.State, q.Result = domain.PublicationSettled, publicationResults(q.Targets)
		return savePublicationRequest(tx, &q)
	}
	q.State = domain.PublicationReady
	q.ExpiresAt = now().Add(10 * time.Minute)
	emit(events, domain.EventTask, q.Scope, q.TaskID)
	return savePublicationRequest(tx, &q)
}

func publicationSelectionMatches(task domain.Task, q domain.PublicationRequest) bool {
	if !q.Selected {
		return len(task.RepositoryIDs) == 0 && len(q.Targets) == 1 && q.Targets[0].RepositoryID == task.ProjectID
	}
	if q.NamedRepositoryID != "" {
		if len(q.Targets) != 1 || q.Targets[0].RepositoryID != q.NamedRepositoryID {
			return false
		}
	} else if len(q.Targets) != len(task.RepositoryIDs) {
		return false
	}
	last := -1
	for _, target := range q.Targets {
		if target.Position <= last || target.Position >= len(task.RepositoryIDs) || target.RepositoryID != task.RepositoryIDs[target.Position] {
			return false
		}
		last = target.Position
	}
	return len(q.Targets) > 0
}

func bindPublicationTree(r domain.Reader, owner domain.Attempt, target *domain.PublicationTarget, selected bool) string {
	originalID, originalTree := owner.ID, owner.Worktree
	if selected {
		tree := owner.RepositoryWorktrees[target.Position]
		if tree.RepositoryID != target.RepositoryID || tree.Name != target.Name {
			return publicationStale
		}
		originalID, originalTree = tree.ID, tree.Worktree
	}
	versions := syncForRepository(owner, target.RepositoryID)
	treeID, tree := versions.tree(originalID, originalTree)
	if tree == nil || tree.State != domain.WorktreeActive {
		return publicationStale
	}
	seal, err := r.WorktreeSeal(owner.ProjectID, treeID)
	if err != nil || seal.Revision == "" {
		return publicationNoTree
	}
	if seal.Branch != target.Branch || seal.BaseCommit != tree.BaseCommit || versions.current != nil && seal.Revision != versions.current.Revision {
		return publicationStale
	}
	target.TreeID, target.Seal = treeID, seal
	if selected || versions.current != nil {
		changed, err := r.PublicationTreeChanged(owner.ProjectID, treeID, seal.Revision)
		if err != nil {
			return publicationNoTree
		}
		if !changed {
			return "本次没有可发布的改动，已跳过。"
		}
	}
	return ""
}
