package platform

import (
	"context"
	"errors"
	"strings"
	"time"

	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const (
	publicationNoTarget = "请在要发布的任务中提出请求。工作台无法确定这次要发布的工作树。"
	publicationNoTree   = "本次任务没有可核对的已封存工作树，未自动发布。"
	publicationRevoked  = "已撤销此前的自动发布请求。已写入远端的内容不会回退，请查看发布记录。"
	publicationStale    = "原发布请求对应的执行、任务授权或仓库已变化，未继续自动发布。"
)

type publicationPrompt struct {
	publication.Instruction
	target     domain.PublicationTarget
	constraint string
}

func (s *Service) publicationPrompt(ctx context.Context, scope domain.Scope, instruction publication.Instruction) publicationPrompt {
	p := publicationPrompt{Instruction: instruction}
	if p.Action == "" || p.Reason != "" {
		return p
	}
	if p.RepositoryCount > 1 {
		p.Reason = "本次任务无法核对多个仓库，请在任务中指定已选的仓库。"
		return p
	}
	var root NodeRoot
	repo, err := view(ctx, s, func(r domain.Reader) (domain.ProjectRepository, error) {
		if err := requireActiveScope(r, scope); err != nil {
			return domain.ProjectRepository{}, err
		}
		repo, err := r.ProjectRepository(scope.ProjectID, scope.ProjectID)
		if err != nil {
			return repo, err
		}
		root, err = resolveExecutionRoot(r, repo.NodeID, repo.RootPath)
		return repo, err
	})
	if err != nil || root.Path != repo.RootPath || root.ResourceKey == "" || root.ResourceKey != repo.ResourceKey {
		p.Reason = "本次任务没有绑定可核对的 Git 仓库，未自动发布。"
		return p
	}
	if p.Repository != "" && !strings.EqualFold(p.Repository, repo.Name) {
		p.Reason = "指定的仓库与本次任务不符，未自动发布。请核对仓库名称。"
		return p
	}
	git, err := workspacefs.OpenPublicationGit(ctx, s.cfg.DataDir, root.LocalPath)
	if err != nil {
		p.Reason = publicationNoTree
		if errors.Is(err, workspacefs.ErrPublicationOrigin) {
			p.Reason = err.Error()
		}
		return p
	}
	defer git.Close()
	branch, err := git.SourceBranch(ctx)
	if err != nil || publicationText(branch) != branch || !publicationBranch.MatchString(worktreeBranch(branch)) {
		p.Reason = "无法核对本次发布的目标分支，未自动发布。"
		return p
	}
	p.target = domain.PublicationTarget{RepositoryID: repo.ID, Name: repo.Name, Revision: repo.Revision,
		NodeID: repo.NodeID, RootKey: repo.ResourceKey, RepositoryKey: git.Key, Repository: git.Repository, Branch: branch}
	return p
}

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
	q, err := tx.ActivePublicationRequest(scope, task)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return settlePublicationRequest(tx, events, q, publicationRevoked)
}

func (p publicationPrompt) record(tx domain.Transaction, events *[]domain.Event, source domain.Message, taskID domain.ID, kind domain.PublicationSource) error {
	if !p.Requested() {
		return nil
	}
	if taskID != "" {
		if err := revokePublication(tx, events, source.Scope, taskID); err != nil {
			return err
		}
	}
	if p.Reason != "" {
		return publicationNotice(tx, events, source.Scope, taskID, p.Reason)
	}
	if p.Action == "" {
		return nil
	}
	if !localRouteTextInScope(source.Scope, source) || source.WorkHold {
		return publicationNotice(tx, events, source.Scope, taskID, publicationStale)
	}
	q := domain.PublicationRequest{Scope: source.Scope, SourceMessageID: source.ID, SourceHash: publicationSourceHash(source.Content, p.constraint),
		Source: kind, TaskID: taskID, Action: p.Action, Target: p.target, State: domain.PublicationWaiting}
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
	if task.Mandate == nil || task.PauseState != "" || task.Status != domain.TaskCompleted && task.Status != domain.TaskOpen {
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
	q.Target.TreeID = owner.ID
	seal, err := tx.WorktreeSeal(q.ProjectID, q.Target.TreeID)
	if err != nil || seal.Revision == "" {
		return settlePublicationRequest(tx, events, q, publicationNoTree)
	}
	if seal.Branch != q.Target.Branch {
		return settlePublicationRequest(tx, events, q, publicationStale)
	}
	q.Target.Seal, q.State = seal, domain.PublicationReady
	q.ExpiresAt = now().Add(10 * time.Minute)
	emit(events, domain.EventTask, q.Scope, q.TaskID)
	return savePublicationRequest(tx, &q)
}
