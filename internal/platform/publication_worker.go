package platform

import (
	"context"
	"errors"
	"fmt"

	"agentworkspace/internal/domain"
)

func publicationSourceHash(content, constraint string) string {
	return hash(string(auditPayload([2]string{content, constraint})))
}

func validatePublicationSource(r domain.Reader, q domain.PublicationRequest) error {
	source, err := r.Message(q.Scope, q.SourceMessageID)
	if err != nil || !localRouteTextInScope(q.Scope, source) ||
		source.TaskID != "" && source.TaskID != q.TaskID || source.SubareaID != "" && source.SubareaID != q.TaskID {
		return publicationChanged
	}
	var constraint string
	if q.Source == domain.PublicationFollowup {
		steer, err := r.MessageSteer(source.ID)
		switch {
		case errors.Is(err, domain.NotFound), err == nil && steer.State == domain.SteerStateRejected:
			input, err := r.PublicationWorkInput(q)
			if err != nil || input.Content != source.Content {
				return publicationChanged
			}
			constraint = input.Constraint
		case err != nil:
			return err
		case steer.State != domain.SteerStateAccepted || steer.Scope != q.Scope || steer.TurnID != q.InputTurnID:
			return publicationChanged
		}
	}
	if publicationSourceHash(source.Content, constraint) != q.SourceHash {
		return publicationChanged
	}
	return nil
}

func validatePublicationRequest(r domain.Reader, q publicationJob) error {
	current, err := r.PublicationRequest(q.Scope, q.SourceMessageID)
	if !now().Before(q.ExpiresAt) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "发布目标确定后已超过 10 分钟，为避免使用过期授权，工作台已停止自动发布。请在原任务中重新提出请求。"}
	}
	if err == nil && q.index >= 0 && q.index < len(current.Targets) && current.Targets[q.index].Revoked {
		return publicationWithdrawn
	}
	if err != nil || !q.matches(current) {
		return publicationChanged
	}
	if err := validatePublicationSource(r, current); err != nil {
		return err
	}
	repo, err := r.ProjectRepository(q.ProjectID, q.Target.RepositoryID)
	if err != nil || repo.NodeID != q.Target.NodeID || repo.ResourceKey != q.Target.RootKey || repo.Revision != q.Target.Revision || repo.Name != q.Target.Name {
		return publicationChanged
	}
	state, err := readWorktreeReview(r, q.ProjectID, q.Target.TreeID)
	if err != nil || state.attempt.ID != q.AttemptID || state.attempt.AssignmentID != q.AssignmentID ||
		state.turn.ID != q.TurnID || state.turn.Scope != q.Scope || state.seal != q.Target.Seal || state.treeID != q.Target.TreeID ||
		q.Selected != (state.repository != nil) || state.repository != nil && state.repository.ID != q.Target.RepositoryID {
		return publicationChanged
	}
	task, err := readPublicationOwner(r, state)
	if err != nil || !publicationSelectionMatches(task.Task, current) || task.ID != q.TaskID || task.Revision != q.TaskRevision || task.Mandate.ID != q.MandateID || task.Mandate.AuthorityGeneration != q.Generation {
		return publicationChanged
	}
	return nil
}

func matchesPublicationTarget(q publicationJob, p domain.WorktreePublication) bool {
	t := q.Target
	return p.Scope == q.Scope && p.TaskID == q.TaskID && p.TaskRevision == q.TaskRevision && p.AttemptID == t.TreeID &&
		p.RepositoryKey == t.RepositoryKey && p.Repository == t.Repository && p.Revision == t.Seal.Revision && t.Branch == t.Seal.Branch && p.Base == worktreeBranch(t.Branch) &&
		p.Branch == "worktree/"+string(q.TaskID) && p.Tree == t.Seal.Tree && p.Parent == t.Seal.BaseCommit && p.Head != "" && p.Head == t.Head
}

func (s *Service) promptGrant(q *publicationJob, action domain.PublicationAction) *publicationGrant {
	return &publicationGrant{
		pin: func(ctx context.Context, p domain.WorktreePublication) error {
			if q.Target.Head != "" {
				return nil
			}
			next := *q
			next.Target.Head = p.Head
			if !matchesPublicationTarget(next, p) {
				return publicationChanged
			}
			err := s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
				if err := validatePublicationRequest(tx, *q); err != nil {
					return err
				}
				current, err := tx.PublicationRequest(q.Scope, q.SourceMessageID)
				if err != nil {
					return err
				}
				current.Targets[q.index] = next.Target
				return savePublicationRequest(tx, &current)
			})
			if err == nil {
				*q = next
			}
			return err
		},
		check: func(r domain.Reader, p domain.WorktreePublication) error {
			allowed := q.Action == action || q.Action == domain.PublicationCreate && action == domain.PublicationPush
			if !allowed || p.Action != action || !matchesPublicationTarget(*q, p) {
				return domain.Forbidden
			}
			return validatePublicationRequest(r, *q)
		},
	}
}

func (s *Service) runPublicationRequest(ctx context.Context, q publicationJob) error {
	var result string
	var pushed, created bool
	var err error
	for _, action := range []domain.PublicationAction{domain.PublicationPush, domain.PublicationCreate} {
		if action == domain.PublicationCreate && q.Action != domain.PublicationCreate {
			break
		}
		grant := s.promptGrant(&q, action)
		key := string(q.SourceMessageID) + ":" + string(action)
		m := domain.Mutation{Key: key, PayloadSHA256: hash(key + ":" + q.SourceHash + ":" + q.Target.Seal.Revision)}
		var out domain.PublicationView
		out, err = s.publishWorktree(ctx, q.ProjectID, q.Target.TreeID, domain.PublicationInput{Action: action}, m, grant)
		if err != nil {
			break
		}
		if out.Status != "succeeded" {
			result = out.Message
			break
		}
		if !matchesPublicationTarget(q, out.WorktreePublication) || out.RemoteHead != q.Target.Head || out.PublishedHead != q.Target.Head {
			err = publicationChanged
			break
		}
		pushed = true
		if action == domain.PublicationCreate {
			if out.PullRequest <= 0 {
				err = publicationRequiresPR
				break
			}
			created = true
			result = fmt.Sprintf("已核对 %s 的远端分支 %s 和 PR #%d。", out.Repository, out.Branch, out.PullRequest)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !staleMessageRoute(err) && !errors.Is(err, domain.PreconditionRequired) {
		return err
	}
	if err != nil {
		result = publicationStale
		var problem domain.Problem
		if errors.As(err, &problem) && problem.Message != "" {
			result = problem.Message
		}
	}
	if pushed && q.Action == domain.PublicationPush {
		result = fmt.Sprintf("已核对 %s 的远端分支 worktree/%s，提交为 %.12s。", q.Target.Repository, q.TaskID, q.Target.Head)
	} else if pushed && !created {
		result = "已确认推送，未确认创建 PR。" + result
	}
	if result == "" {
		result = "无法核对远端操作结果，请刷新 GitHub 状态。"
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, readErr := tx.PublicationRequest(q.Scope, q.SourceMessageID)
		if errors.Is(readErr, domain.NotFound) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		revoked := q.index < len(current.Targets) && current.Targets[q.index].Revoked
		if current.State == domain.PublicationSettled || revoked {
			if pushed && q.index < len(current.Targets) && (current.Targets[q.index].Result == "" || revoked) {
				if revoked && q.Action == domain.PublicationCreate && errors.Is(err, publicationWithdrawn) {
					result = "已确认推送。创建 PR 的请求已撤销。"
				}
				return publicationNotice(tx, events, q.Scope, q.TaskID, publicationText(q.Target.Name)+"："+result)
			}
			return nil
		}
		if !q.matches(current) {
			return domain.Conflict
		}
		target := &current.Targets[q.index]
		target.Result = result
		target.Succeeded = pushed && (q.Action == domain.PublicationPush || created)
		return finishPublicationTarget(tx, events, current, q.index)
	})
}

func finishPublicationTarget(tx domain.Transaction, events *[]domain.Event, current domain.PublicationRequest, index int) error {
	target := current.Targets[index]
	if len(current.Targets) == 1 && !target.Revoked {
		return settlePublicationRequest(tx, events, current, target.Result)
	}
	notice := publicationText(target.Name) + "：" + target.Result
	succeeded, revoked, remaining := 0, 0, 0
	for _, item := range current.Targets {
		if item.Result == "" {
			remaining++
		}
		if item.Succeeded {
			succeeded++
		}
		if item.Revoked {
			revoked++
		}
	}
	if remaining == 0 {
		current.State = domain.PublicationSettled
		current.Result = publicationResults(current.Targets)
		if len(current.Targets) > 1 {
			notice += fmt.Sprintf("\n已确认 %d 个仓库发布成功。", succeeded)
			if revoked > 0 {
				notice += fmt.Sprintf("已撤销 %d 个仓库的自动发布。", revoked)
			}
			if incomplete := len(current.Targets) - succeeded - revoked; incomplete > 0 {
				notice += fmt.Sprintf("另有 %d 个仓库未完成发布，请核对各仓库的结果。", incomplete)
			}
		}
	}
	if err := savePublicationRequest(tx, &current); err != nil {
		return err
	}
	return publicationNotice(tx, events, current.Scope, current.TaskID, notice)
}
