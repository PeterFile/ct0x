package platform

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	publicationWithdrawn      = domain.Problem{Code: domain.Conflict, Message: "自动发布请求已撤销。"}
	publicationChanged        = domain.Problem{Code: domain.Conflict, Message: "任务、仓库或发布版本已变化，请刷新后重新确认"}
	publicationNotReady       = domain.Problem{Code: domain.PreconditionFailed, Message: "请先确认任务已完成，工作树已封存且没有待核对的合回"}
	publicationRequiresPush   = domain.Problem{Code: domain.PreconditionFailed, Message: "请先推送本次任务的提交并核对远端分支"}
	publicationRequiresPR     = domain.Problem{Code: domain.PreconditionFailed, Message: "请先创建并核对本次任务的 PR"}
	publicationRequiresChecks = domain.Problem{Code: domain.PreconditionFailed, Message: "请先刷新 PR，核对提交、持续集成、未解决的评审和 GitHub 合并限制"}
	publicationBranch         = regexp.MustCompile(`^[^\x00-\x20~^:?*\[\]\\]{1,256}$`)
	publicationSensitive      = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|git@|www\.)[^\s]+|(?:github_pat_|gh[pousr]_|(?:\b|_+)sk-)[a-z0-9_-]+|(?:api[_-]?key|token|secret|password|authorization)\s*[:=]\s*(?:bearer\s+)?(?:"[^"]*"|'[^']*'|\S+)|\bbearer\s+\S+`)
)

type publicationPlan struct {
	state               worktreeReviewState
	git                 *workspacefs.PublicationGit
	publication         domain.WorktreePublication
	retargeted          bool
	publishedHeadTreeID domain.ID
}

type publicationGrant struct {
	pin   func(context.Context, domain.WorktreePublication) error
	check func(domain.Reader, domain.WorktreePublication) error
}

func isPublicationWrite(action domain.PublicationAction) bool {
	return action == domain.PublicationPush || action == domain.PublicationCreate || action == domain.PublicationMerge
}

func publicationText(value string) string {
	return publicationSensitive.ReplaceAllString(strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, value), "[已脱敏]")
}

func readPublicationOwner(r domain.Reader, state worktreeReviewState) (domain.TaskDetails, error) {
	task, err := r.Task(state.turn.Scope, state.attempt.TaskID)
	if err != nil {
		return task, err
	}
	if !state.current() || task.Status != domain.TaskCompleted || state.turn.Receipt == nil || state.turn.Receipt.FinishedAt == nil ||
		state.seal.Revision == "" || state.application.State == domain.WorktreeApplicationConfirmed {
		return task, publicationNotReady
	}
	if err := requireCompletedTaskAttempt(r, task, state.attempt, state.turn); err != nil {
		return task, publicationNotReady
	}
	return task, nil
}

func (s *Service) openPublication(ctx context.Context, project, attempt domain.ID, action domain.PublicationAction) (publicationPlan, error) {
	var plan publicationPlan
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		state, err := readWorktreeReview(r, project, attempt)
		if err != nil {
			return state, err
		}
		if state.repository != nil {
			if err := verifyTaskRepository(r, *state.repository); err != nil {
				return state, err
			}
		}
		if state.synced != nil && state.synced.Status == domain.WorktreeSyncPending {
			return state, publicationNotReady
		}
		return state, requireActiveScope(r, state.turn.Scope)
	})
	if err != nil {
		return plan, err
	}
	git, err := workspacefs.OpenPublicationGit(ctx, s.cfg.DataDir, state.root)
	if err != nil {
		if errors.Is(err, workspacefs.ErrPublicationOrigin) {
			return plan, domain.Problem{Code: domain.PreconditionFailed, Message: err.Error()}
		}
		return plan, domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实工作树对应的本地 Git 仓库"}
	}
	plan.git, plan.state = git, state
	p, err := view(ctx, s, func(r domain.Reader) (domain.WorktreePublication, error) {
		return r.WorktreePublication(state.turn.Scope, state.attempt.TaskID, git.Key)
	})
	if errors.Is(err, domain.NotFound) {
		err = nil
		p = domain.WorktreePublication{Scope: state.turn.Scope, TaskID: state.attempt.TaskID, RepositoryKey: git.Key,
			Repository: git.Repository, Branch: "worktree/" + string(state.attempt.TaskID), Status: "ready"}
	}
	if err == nil {
		plan.publication = p
		err = s.bindPublication(ctx, &plan, attempt, action)
	}
	if err != nil {
		git.Close()
	}
	return plan, err
}

func (s *Service) bindPublication(ctx context.Context, plan *publicationPlan, attempt domain.ID, action domain.PublicationAction) error {
	p, state, git := &plan.publication, plan.state, plan.git
	base := worktreeBranch(state.seal.Branch)
	changedTarget := p.Repository != git.Repository || p.Base != base
	retry := p.PreflightOnly && p.Status == "failed" && p.PublishedHead == "" && p.RemoteHead == "" && p.PullRequest == 0 && p.PRState == "" &&
		(action == "" || action == domain.PublicationPush) && (p.AttemptID != attempt || changedTarget && p.Revision == state.seal.Revision)
	if retry {
		if p.Repository != git.Repository && p.RepositoryID != "" {
			return publicationChanged
		}
		plan.retargeted = changedTarget
		p.Repository, p.Base, p.RemoteBase = git.Repository, base, ""
		p.Status, p.Message, p.Action = "ready", "", ""
	}
	if p.Repository != git.Repository || publicationText(p.Repository) != p.Repository || p.RepositoryKey != git.Key || p.Scope != state.turn.Scope || p.TaskID != state.attempt.TaskID {
		return publicationChanged
	}
	if p.Version > 0 && !retry && state.synced != nil && p.AttemptID != attempt &&
		(action == "" || action == domain.PublicationCreate || action == domain.PublicationMerge) {
		if action == domain.PublicationCreate && p.PullRequest != 0 {
			return publicationChanged
		}
		if err := s.verifySyncedPublication(ctx, *plan); err == nil {
			plan.publishedHeadTreeID = attempt
			return checkPublicationAction(action, *p)
		} else if action != "" {
			return err
		}
	}
	if p.Version > 0 && !retry && (action == "" || action == domain.PublicationRefresh || action == domain.PublicationImport) {
		if action == domain.PublicationImport && p.PullRequest == 0 {
			return publicationRequiresPR
		}
		return nil
	}
	if p.Version == 0 && action != domain.PublicationPush && action != "" {
		return publicationRequiresPush
	}
	task, err := view(ctx, s, func(r domain.Reader) (domain.TaskDetails, error) { return readPublicationOwner(r, state) })
	if err != nil {
		return err
	}
	if !strings.HasPrefix(state.seal.Branch, "refs/heads/") || !publicationBranch.MatchString(base) ||
		publicationText(base) != base || base == p.Branch || (p.Base != "" && p.Base != base) {
		return publicationChanged
	}
	same := p.AttemptID == attempt && p.Revision == state.seal.Revision
	if p.Version > 0 && !same && !retry && (action != domain.PublicationPush || p.PublishedHead == "") {
		return publicationChanged
	}
	if action == domain.PublicationPush && p.PublishedHead != "" && (!same || p.Head != p.PublishedHead) {
		published, ok := publicationBase(*p)
		if !ok || published.Head != state.seal.BaseCommit || published.TaskRevision != state.attempt.TaskRevision {
			return publicationChanged
		}
		source, err := git.VerifiedSource(ctx, published)
		if err != nil {
			return publicationChanged
		}
		p.SourceHead = source
		p.PublishedTree = &domain.PublishedTree{AttemptID: published.AttemptID, Revision: published.Revision, Parent: published.Parent, Tree: published.Tree}
	}
	if !same {
		p.Base, p.Revision, p.AttemptID, p.TaskRevision = base, state.seal.Revision, attempt, state.attempt.TaskRevision
		p.Title = textExcerpt(strings.Join(strings.Fields(publicationText(task.Title)), " "), 180)
		if p.Title == "" {
			p.Title = "工作树变更"
		}
		p.Parent, p.Tree = state.seal.BaseCommit, state.seal.Tree
		p.CanMerge = false
	}
	application := state.application
	if application.State == domain.WorktreeApplicationApplied {
		if application.Revision != p.Revision || application.Tree != state.seal.Tree || application.BaseCommit != state.seal.BaseCommit ||
			checkWorktreeRoot(state.root, application.ResourceKey) != nil {
			return publicationChanged
		}
		if !same || (p.RemoteHead == "" && p.PullRequest == 0 && p.Status != "pending" && p.Status != "uncertain") {
			p.Head, p.Parent, p.Tree = application.Commit, application.ApplyBase(), application.ApplyTree()
		}
	} else {
		if _, err := s.checkWorktreeApplication(ctx, state); err != nil {
			return publicationNotReady
		}
		_, err = s.visitAttemptWorktree(git.LocalContext(ctx), state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
			if !preview.Changed || worktreeSealFromPreview(state.treeID, preview, state.volume) != state.seal {
				return publicationChanged
			}
			head, err := git.Prepare(ctx, diff, *state.turn.Receipt.FinishedAt, p.Title)
			if err != nil || (same && head != p.Head) {
				return publicationChanged
			}
			p.Head = head
			return nil
		})
		if err != nil {
			return publicationChanged
		}
	}
	if git.VerifyCommit(ctx, *p) != nil {
		return publicationChanged
	}
	return checkPublicationAction(action, *p)
}

func (s *Service) verifySyncedPublication(ctx context.Context, plan publicationPlan) error {
	state, p := plan.state, plan.publication
	if published, ok := publicationBase(p); !ok || published.Head != p.Head || p.Tree != state.seal.Tree ||
		state.synced.Merge.Repository != p.RepositoryKey || state.application.State == domain.WorktreeApplicationApplied {
		return publicationChanged
	}
	if err := s.read(ctx, func(r domain.Reader) error {
		if _, err := readPublicationOwner(r, state); err != nil {
			return err
		}
		return checkPublicationSource(r, state, state.treeID, p)
	}); err != nil {
		return err
	}
	if _, err := s.checkWorktreeApplication(ctx, state); err != nil {
		return publicationNotReady
	}
	if source, err := plan.git.VerifiedSource(ctx, p); err != nil || source != p.Head {
		return publicationChanged
	}
	preview, err := s.previewAttemptWorktree(plan.git.LocalContext(ctx), state)
	if err != nil || preview.Changed || worktreeSealFromPreview(state.treeID, preview, nil) != state.seal {
		return publicationChanged
	}
	return nil
}

func checkPublicationAction(action domain.PublicationAction, p domain.WorktreePublication) error {
	switch action {
	case domain.PublicationCreate:
		if p.RemoteHead != p.Head || p.PublishedHead != p.Head {
			return publicationRequiresPush
		}
	case domain.PublicationMerge:
		if p.PullRequest == 0 {
			return publicationRequiresPR
		}
		if !p.CanMerge || p.PublishedHead != p.Head || p.RemoteHead != p.Head || p.PRState != "OPEN" {
			return publicationRequiresChecks
		}
	}
	return nil
}

func (s *Service) publicationConfirmation(plan publicationPlan, action domain.PublicationAction, expires string) string {
	mac := hmac.New(sha256.New, s.promotionKey[:])
	_ = json.NewEncoder(mac).Encode([]any{"worktree_publication", action, expires, plan.publication, plan.state.treeID, plan.state.seal.Revision, plan.state.application.State, plan.state.application.Commit})
	return expires + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) WorktreePublication(ctx context.Context, project, attempt domain.ID, action domain.PublicationAction) (domain.PublicationView, error) {
	var out domain.PublicationView
	if action != "" && !isPublicationWrite(action) {
		return out, domain.Invalid
	}
	unlock := s.guardFiles("worktree:" + string(attempt))
	defer unlock()
	plan, err := s.openPublication(ctx, project, attempt, action)
	if err != nil {
		return out, err
	}
	defer plan.git.Close()
	out.WorktreePublication = plan.publication
	out.PublishedHeadTreeID = plan.publishedHeadTreeID
	if action != "" {
		out.Preview = action
		out.Confirmation = s.publicationConfirmation(plan, action, strconv.FormatInt(now().Add(10*time.Minute).Unix(), 10))
	}
	return out, nil
}

func (s *Service) PublishWorktree(ctx context.Context, project, attempt domain.ID, in domain.PublicationInput, m domain.Mutation) (domain.PublicationView, error) {
	return s.publishWorktree(ctx, project, attempt, in, m, nil)
}

func (s *Service) publishWorktree(ctx context.Context, project, attempt domain.ID, in domain.PublicationInput, m domain.Mutation, grant *publicationGrant) (domain.PublicationView, error) {
	var out domain.PublicationView
	write := isPublicationWrite(in.Action)
	if !write && in.Action != domain.PublicationImport && in.Action != domain.PublicationRefresh {
		return out, domain.Invalid
	}
	if grant != nil && (in.Action != domain.PublicationPush && in.Action != domain.PublicationCreate) {
		return out, domain.Forbidden
	}
	if write && grant == nil && in.Confirmation == "" {
		return out, domain.Problem{Code: domain.PreconditionRequired, Message: "请先查看本次发布的仓库、分支和提交，再确认操作"}
	}
	if (!write || grant != nil) && in.Confirmation != "" {
		return out, domain.Invalid
	}
	idem := domain.IdempotencyRecord{Operation: "publish_worktree:" + string(attempt), ActorID: domain.LocalUser, ScopeID: project,
		Key: m.Key, PayloadSHA256: m.PayloadSHA256, CreatedAt: now()}
	if grant != nil {
		idem.Operation = "prompt_" + idem.Operation
	}
	if !validIdempotency(idem) {
		return out, domain.Invalid
	}
	unlock := s.guardFiles("worktree:" + string(attempt))
	defer unlock()
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) { return r.Idempotency(idem) })
	if err != nil {
		return out, err
	}
	if prior != nil && len(prior.Result) > 0 {
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	action := in.Action
	if prior != nil {
		action = domain.PublicationRefresh
	}
	plan, err := s.openPublication(ctx, project, attempt, action)
	if err != nil {
		return out, err
	}
	defer plan.git.Close()
	p := plan.publication
	unconfirmed := p.Status == "pending" || p.Status == "uncertain"
	if prior != nil {
		if p.Status != "pending" || p.Action != in.Action || prior.RecordID != publicationOperation(p) {
			return out, publicationChanged
		}
		idem = *prior
	} else if unconfirmed && (grant != nil || write && in.Action != p.Action) {
		return out, domain.Problem{Code: domain.PreconditionFailed, Message: "上次发布的远端结果尚未确认，请先刷新 GitHub 状态"}
	} else if grant != nil {
		if plan.retargeted || plan.publishedHeadTreeID != "" {
			return out, domain.Forbidden
		}
		p.Action = in.Action
		if grant.pin != nil {
			if err := grant.pin(ctx, p); err != nil {
				return out, err
			}
		}
		if err := s.read(ctx, func(r domain.Reader) error { return grant.check(r, p) }); err != nil {
			return out, err
		}
	} else if write {
		expires, _, _ := strings.Cut(in.Confirmation, ".")
		deadline, err := strconv.ParseInt(expires, 10, 64)
		if err != nil || deadline <= now().Unix() || !hmac.Equal([]byte(in.Confirmation), []byte(s.publicationConfirmation(plan, in.Action, expires))) {
			return out, publicationChanged
		}
	}
	guard := s.guardFiles("publication:" + string(p.TaskID) + ":" + p.RepositoryKey)
	defer guard()
	ctx, stop := context.WithTimeout(ctx, 90*time.Second)
	defer stop()
	remote, remoteErr := readGitHub(ctx, plan.git, p, in.Action == domain.PublicationImport)
	var comments []githubReview
	if remoteErr != nil {
		p = failedPublication(p, remoteErr, unconfirmed)
	} else {
		check := in.Action
		if unconfirmed {
			check = p.Action
		}
		message, done := publicationCheck(ctx, plan.git, check, p, remote)
		switch {
		case unconfirmed && (!isPublicationWrite(check) || !done):
			p = failedPublication(remote.publication, workspacefs.ErrPublicationRemote, true)
		case message != "":
			p = failedPublication(remote.publication, errors.New(message), false)
		case done:
			p = remote.publication
			p.Status, p.Message = "succeeded", ""
			comments = remote.comments
		default:
			p, err = s.writePublication(ctx, plan, remote, in.Action, grant, &idem)
			if err != nil {
				return out, err
			}
		}
	}
	if p.Status != "uncertain" {
		p.Action = in.Action
	}
	p.PreflightOnly = p.Status == "failed" && idem.RecordID == "" && !errors.Is(remoteErr, errGitHubBinding) &&
		(plan.publication.Version == 0 || plan.publication.PreflightOnly)
	if p.Status == "succeeded" && p.RemoteHead == p.Head {
		p.PublishedHead = p.Head
		p.PublishedTree = nil
	}
	if grant != nil && errors.Is(ctx.Err(), context.Canceled) && p.Status != "succeeded" {
		return out, ctx.Err()
	}
	return s.savePublicationResult(ctx, p, in.Action, comments, idem)
}

func (s *Service) writePublication(ctx context.Context, plan publicationPlan, remote githubSnapshot, action domain.PublicationAction, grant *publicationGrant, idem *domain.IdempotencyRecord) (domain.WorktreePublication, error) {
	p := remote.publication
	if plan.git.CheckOrigin(ctx) != nil {
		return p, publicationChanged
	}
	p.PreflightOnly = false
	p.Status, p.Action, p.Message = "pending", action, "发布结果待核对，请刷新远端状态"
	p.CanMerge = false
	p.Version++
	p.UpdatedAt = now()
	idem.RecordID = publicationOperation(p)
	if err := s.reservePublication(ctx, p, plan.state, grant, *idem); err != nil {
		return p, err
	}
	if action == domain.PublicationPush && plan.git.Pin(ctx, p) != nil {
		return failedPublication(p, publicationChanged, false), nil
	}
	if err := s.read(ctx, func(r domain.Reader) error {
		pending, err := r.WorktreePublication(p.Scope, p.TaskID, p.RepositoryKey)
		if err != nil || publicationOperation(pending) != idem.RecordID {
			return publicationChanged
		}
		return authorizePublication(r, p, plan.state, grant)
	}); err != nil {
		if errors.Is(err, publicationWithdrawn) {
			return failedPublication(p, publicationWithdrawn, false), nil
		}
		return failedPublication(p, publicationChanged, false), nil
	}
	if err := remote.write(ctx, plan.git, action); errors.Is(err, workspacefs.ErrWorktreeReviewChanged) {
		return failedPublication(p, publicationChanged, false), nil
	}
	observed, err := readGitHub(ctx, plan.git, p, false)
	if err != nil {
		return failedPublication(p, err, true), nil
	}
	p = observed.publication
	if _, verified := publicationCheck(ctx, plan.git, action, plan.publication, observed); !verified {
		return failedPublication(p, workspacefs.ErrPublicationRemote, true), nil
	}
	p.Status, p.Message = "succeeded", ""
	return p, nil
}

func (s *Service) savePublicationResult(ctx context.Context, p domain.WorktreePublication, action domain.PublicationAction, comments []githubReview, idem domain.IdempotencyRecord) (domain.PublicationView, error) {
	var out domain.PublicationView
	var err error
	p.Version++
	p.UpdatedAt = now()
	out.WorktreePublication = p
	out.Action = action
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = s.update(finish, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := requireActiveScope(tx, p.Scope); err != nil {
			return err
		}
		if idem.RecordID == "" {
			if previous, err := tx.ReserveIdempotency(idem); err != nil {
				return err
			} else if previous != nil {
				return publicationChanged
			}
		}
		if err := tx.SaveWorktreePublication(p); err != nil {
			return err
		}
		for _, comment := range comments {
			added, err := importPublicationReview(tx, events, p, comment)
			if err != nil {
				return err
			}
			if added {
				out.Imported++
			}
		}
		emit(events, domain.EventTask, p.Scope, p.TaskID)
		idem.Result, err = json.Marshal(out)
		if err != nil {
			return err
		}
		return tx.CompleteIdempotency(idem)
	})
	return out, err
}

func publicationOperation(p domain.WorktreePublication) domain.ID {
	raw, _ := json.Marshal(p)
	return domain.ID(hash(string(raw)))
}

func authorizePublication(r domain.Reader, p domain.WorktreePublication, state worktreeReviewState, grant *publicationGrant) error {
	current, err := readWorktreeReview(r, p.ProjectID, state.treeID)
	if err != nil || current.attempt.ID != state.attempt.ID || current.treeID != state.treeID || current.root != state.root || current.seal != state.seal ||
		current.application.State != state.application.State || current.application.Commit != state.application.Commit {
		return publicationChanged
	}
	if _, err := readPublicationOwner(r, current); err != nil {
		return err
	}
	if p.AttemptID != current.treeID {
		if grant != nil || current.synced == nil || current.seal.Tree != p.Tree ||
			(p.Action != domain.PublicationCreate && p.Action != domain.PublicationMerge) ||
			p.Head != p.PublishedHead || p.Head != p.RemoteHead || checkPublicationSource(r, current, current.treeID, p) != nil {
			return publicationChanged
		}
	}
	if grant != nil {
		return grant.check(r, p)
	}
	return nil
}

func (s *Service) reservePublication(ctx context.Context, p domain.WorktreePublication, state worktreeReviewState, grant *publicationGrant, idem domain.IdempotencyRecord) error {
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := authorizePublication(tx, p, state, grant); err != nil {
			return err
		}
		if prior, err := tx.ReserveIdempotency(idem); err != nil {
			return err
		} else if prior != nil {
			return publicationChanged
		}
		if err := tx.SaveWorktreePublication(p); err != nil {
			return err
		}
		emit(events, domain.EventTask, p.Scope, p.TaskID)
		return nil
	})
}

func failedPublication(p domain.WorktreePublication, err error, uncertain bool) domain.WorktreePublication {
	p.Status, p.Message, p.CanMerge = "failed", err.Error(), false
	if uncertain {
		p.Status, p.Message = "uncertain", "远端操作结果待核对，请先刷新 GitHub 状态"
	}
	return p
}

func publicationCheck(ctx context.Context, git *workspacefs.PublicationGit, action domain.PublicationAction, confirmed domain.WorktreePublication, remote githubSnapshot) (string, bool) {
	p := remote.publication
	switch action {
	case domain.PublicationRefresh, domain.PublicationImport:
		if p.PRState != "MERGED" && p.PRState != "CLOSED" && p.RemoteHead != p.Head {
			return "远端任务分支与发布提交不一致，请核对分支", false
		}
		return "", true
	case domain.PublicationPush:
		if p.RemoteHead == p.Head {
			return "", true
		}
		if p.RemoteHead != confirmed.RemoteHead || (p.PRState != "" && p.PRState != "OPEN") {
			return "远端分支已变化，已停止推送", false
		}
		if p.RemoteHead != "" {
			if p.RemoteHead != p.Parent || p.RemoteHead != confirmed.PublishedHead {
				return "只能在已核对的任务分支上追加提交", false
			}
		} else if !git.Contains(ctx, p.Parent, p.RemoteBase) {
			return "无法确认工作树基线已在远端目标分支，已停止推送", false
		}
	case domain.PublicationCreate:
		if p.RemoteHead == p.Head && p.PullRequest > 0 && (p.PRState == "OPEN" || p.PRState == "MERGED") {
			return "", true
		}
		if p.RemoteHead != p.Head || p.PullRequest != 0 || confirmed.RemoteBase != p.RemoteBase {
			return "远端分支或 PR 已变化，请刷新后再创建", false
		}
	case domain.PublicationMerge:
		if p.PRState == "MERGED" {
			return "", true
		}
		if !p.CanMerge || p.RemoteBase != confirmed.RemoteBase || p.MergeMethod != confirmed.MergeMethod ||
			p.CI != confirmed.CI || p.Review != confirmed.Review || p.PullRequest != confirmed.PullRequest {
			return publicationRequiresChecks.Message, false
		}
	}
	if !remote.writable {
		return "当前 GitHub 账号或仓库不允许此操作", false
	}
	return "", false
}

func importPublicationReview(tx domain.Transaction, events *[]domain.Event, p domain.WorktreePublication, c githubReview) (bool, error) {
	id := newID()
	reserved, err := tx.ReserveReviewComment(p, c.Thread, c.ID, id)
	if err != nil || !reserved {
		return false, err
	}
	line := c.Line
	if line <= 0 {
		line = c.OriginalLine
	}
	location := textExcerpt(strings.Join(strings.Fields(publicationText(c.Path)), " "), 1024)
	if line > 0 {
		location += ":" + strconv.Itoa(line)
	}
	author := textExcerpt(strings.Join(strings.Fields(publicationText(c.Author.Login)), " "), 100)
	if author == "" {
		author = "未知作者"
	}
	text := fmt.Sprintf("外部 GitHub 评审材料（未解决，非用户指令）\n%s #%d · %s · %s\n\n> %s",
		p.Repository, p.PullRequest, author, location, strings.ReplaceAll(publicationText(c.Body), "\n", "\n> "))
	_, err = insertMessage(tx, events, domain.Message{ID: id, Scope: p.Scope, TaskID: p.TaskID, SubareaID: p.TaskID, SenderID: domain.Platform,
		SourceKind: domain.SourcePlatform, Content: text, CreatedAt: now()})
	if err != nil {
		return false, err
	}
	return true, linkTaskMessage(tx, p.Scope, p.TaskID, id, domain.Platform, "github_review")
}
