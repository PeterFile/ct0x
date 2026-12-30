package platform

import (
	"context"
	"path/filepath"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type worktreeRun struct {
	treeID           domain.ID
	repository       domain.ProjectRepository
	previousWorktree domain.ID
	previousRevision string
	continuation     *workspacefs.WorktreeContinuation
	preexisting      map[string]bool
	seal             domain.WorktreeSeal
	changed          bool
}

func claimTaskRepositories(r domain.Reader, task domain.Task, member domain.ID) ([]domain.ProjectRoot, []worktreeRun, error) {
	repos, err := r.TaskRepositories(domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}, task.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(repos) != len(task.RepositoryIDs) || len(repos) == 0 {
		return nil, nil, repositoryChanged
	}
	sources := make([]domain.ProjectRoot, len(repos))
	trees := make([]worktreeRun, len(repos))
	for i, repo := range repos {
		if repo.ID != task.RepositoryIDs[i] {
			return nil, nil, repositoryChanged
		}
		if err := verifyTaskRepository(r, repo); err != nil {
			return nil, nil, err
		}
		sources[i] = repositorySource(repo, member)
		trees[i].repository = repo
	}
	return sources, trees, nil
}

func verifySelectedSource(r domain.Reader, job run, task domain.TaskDetails) error {
	if task.Status != domain.TaskOpen || task.PauseState != "" || task.Mandate.AuthorityKind != domain.ExplicitAuthority || len(task.RepositoryIDs) != len(job.repositories) {
		return domain.Forbidden
	}
	repositories, err := r.TaskRepositories(job.turn.Scope, task.ID)
	if err != nil {
		return err
	}
	index := slices.Index(task.RepositoryIDs, job.repository.ID)
	if index < 0 || index >= len(repositories) || repositories[index] != job.repository || job.repositories[index].treeID != job.treeID {
		return repositoryChanged
	}
	return verifyTaskRepository(r, job.repository)
}

func (s *Service) checkRepositoryDriver(node *executionNode, id string) error {
	status := s.nodeProviderStatus(node, id)
	if node.ID != s.defaultNode || status.ID != id || !status.Capabilities.Workspace || status.BoundaryEnforcement != domain.BoundaryEnforced ||
		supportsNativeScope(node.Transport, id) || supportsWorktreeVolume(node.Transport, id) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "当前执行器不支持受系统沙箱保护的选仓任务，请切换执行器"}
	}
	return nil
}

func (s *Service) prepareRepositoryWorktrees(ctx context.Context, job *run) error {
	if err := s.checkRepositoryDriver(job.node, job.route.ProviderID); err != nil {
		return err
	}
	job.repositories[0].treeID = job.attempt.ID
	if job.pausedWorktree != "" {
		part := *job
		part.worktreeRun = job.repositories[0]
		part.previousWorktree = job.pausedWorktree
		paused, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
			return readContinuationWorktree(r, part)
		})
		if err != nil || paused.attempt.ID != job.pausedWorktree || paused.attempt.State != domain.RunNotStarted {
			return worktreeContinuationBlocked
		}
		if job.previousWorktree == job.pausedWorktree {
			job.previousWorktree = ""
		}
		job.pausedWorktree = ""
	}
	var previous domain.Attempt
	if job.previousWorktree != "" {
		var err error
		previous, err = view(ctx, s, func(r domain.Reader) (domain.Attempt, error) {
			previous, err := r.Attempt(job.turn.ProjectID, job.previousWorktree)
			if err != nil {
				return previous, err
			}
			if x := job.executor; x != nil && x.WakeupID == job.wakeup.ID {
				if x.AttemptID != previous.ID || x.TurnID != previous.TurnID || x.AssignmentID != previous.AssignmentID {
					return previous, staleExecutorSwitch
				}
				if err := verifyExecutorSwitch(r, *job); err != nil {
					return previous, err
				}
				task, err := r.Task(job.turn.Scope, job.turn.TaskID)
				if err != nil {
					return previous, err
				}
				if err := requireRepositorySeals(r, task.Task, previous); err != nil {
					return previous, err
				}
			}
			return previous, nil
		})
		if err != nil || previous.TaskID != job.attempt.TaskID || previous.TaskRevision != job.attempt.TaskRevision || previous.ChannelID != job.attempt.ChannelID ||
			len(previous.RepositoryWorktrees) != len(job.repositories) {
			return worktreeContinuationBlocked
		}
	}
	for i := range job.repositories {
		target := &job.repositories[i]
		if i != 0 {
			target.treeID = newID()
		}
		if previous.ID != "" {
			prior := previous.RepositoryWorktrees[i]
			if prior.RepositoryID != target.repository.ID || prior.Worktree == nil {
				return worktreeContinuationBlocked
			}
			target.previousWorktree = prior.ID
		}
		if _, err := s.checkedRepository(ctx, target.repository); err != nil {
			return err
		}
		part := *job
		part.worktreeRun = *target
		part.wakeup.UseWorktree = true
		part.wakeup.BaseCommit = ""
		tree, err := s.prepareWorktree(ctx, &part, false)
		*target = part.worktreeRun
		if err != nil {
			return err
		}
		if tree == nil {
			return repositoryChanged
		}
		part.attempt.Worktree = tree
		target.preexisting = part.sourceChanges(ctx)
		if i == 0 {
			job.attempt.Worktree = tree
		}
		job.attempt.RepositoryWorktrees = append(job.attempt.RepositoryWorktrees, domain.RepositoryWorktree{
			ID: target.treeID, RepositoryID: target.repository.ID, Name: target.repository.Name, Worktree: tree,
		})
	}
	return nil
}

func (job run) closeRepositoryWorktrees() {
	for _, target := range job.repositories {
		if target.continuation != nil {
			target.continuation.Close()
		}
	}
}

func (s *Service) bindRepositoryWorktrees(ctx context.Context, job run, request *domain.RunRequest) error {
	boundary := request.Boundary
	if boundary == nil || boundary.ProtectedHomes == nil || request.CWD != job.attempt.Worktree.Path || len(job.attempt.RepositoryWorktrees) != len(job.repositories) {
		return domain.Forbidden
	}
	bound, err := view(ctx, s, func(r domain.Reader) ([]domain.ProjectRepository, error) {
		if err := verifyRepositoryLaunch(r, job); err != nil {
			return nil, err
		}
		return r.ProjectRepositories(job.project.ID)
	})
	if err != nil {
		return err
	}
	for _, repo := range bound {
		boundary.ProtectedHomes = append(boundary.ProtectedHomes, repo.RootPath, repo.GitCommonPath)
	}
	for i, part := range job.repositories {
		tree := job.attempt.RepositoryWorktrees[i]
		if err := workspacefs.CheckRepositoryRoot(ctx, tree.Worktree.Path, part.repository.GitCommonPath); err != nil {
			return repositoryChanged
		}
		boundary.WorktreeMarkers = append(boundary.WorktreeMarkers, filepath.Join(tree.Worktree.Path, ".git"))
	}
	if job.project.RootPath != "" && !slices.Contains(boundary.ProtectedHomes, job.project.RootPath) {
		boundary.ProtectedHomes = append(boundary.ProtectedHomes, job.project.RootPath)
		if common := projectGitDirectory(job.project.RootPath); common.key != "" {
			boundary.ProtectedHomes = append(boundary.ProtectedHomes, common.path)
		}
	}
	return nil
}

func verifyRepositoryLaunch(r domain.Reader, job run) error {
	claims, err := r.Claims(job.turn.ID)
	if err != nil {
		return err
	}
	if len(claims) != len(job.repositories) {
		return domain.Forbidden
	}
	for i, target := range job.repositories {
		part := job
		part.worktreeRun = target
		if err := verifyWorktreeLaunch(r, part, part.worktreeSourceRoot()); err != nil {
			return err
		}
		state, err := readWorktreeReview(r, job.turn.ProjectID, target.treeID)
		if err != nil {
			return err
		}
		tree := job.attempt.RepositoryWorktrees[i]
		if state.attempt.ID != job.attempt.ID || state.turn.ID != job.turn.ID || state.repository == nil || state.repository.ID != target.repository.ID ||
			state.treeID != tree.ID || *state.attempt.Worktree != *tree.Worktree || tree.Worktree.State != domain.WorktreeActive {
			return domain.Forbidden
		}
		root, err := localNodeRoot(tree.Worktree.Path)
		if err != nil || !slices.ContainsFunc(claims, func(claim domain.ResourceClaim) bool {
			return claim.MemberID == job.member.ID && claim.Scope == job.turn.Scope && claim.AttemptID == job.attempt.ID && claim.NodeID == job.node.ID && claim.Key == root.ResourceKey
		}) {
			return domain.Forbidden
		}
	}
	return nil
}

func (s *Service) captureRepositoryChanges(ctx context.Context, job run) (domain.RunChanges, bool) {
	changes := domain.RunChanges{Scope: job.turn.Scope, RunID: job.turn.ID, AttemptID: job.attempt.ID, MemberID: job.member.ID, Source: "worktree"}
	complete := len(job.repositories) == len(job.attempt.RepositoryWorktrees)
	for i, tree := range job.attempt.RepositoryWorktrees {
		part := job
		part.worktreeRun = job.repositories[i]
		part.attempt.Worktree = tree.Worktree
		state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
			return readWorktreeReview(r, job.turn.ProjectID, tree.ID)
		})
		if err != nil || state.attempt.ID != job.attempt.ID || state.repository == nil || state.repository.ID != tree.RepositoryID || *state.attempt.Worktree != *tree.Worktree {
			complete = false
			continue
		}
		seal, result := s.captureWorktreeChanges(ctx, &part, domain.WorktreeSeal{}, volumeCompletion{})
		if seal.Revision == "" {
			complete = false
			continue
		}
		job.repositories[i].seal, job.repositories[i].changed = seal, part.changed
		if changes.Revision == "" {
			changes.Revision = seal.Revision
		} else {
			changes.Revision = hash(changes.Revision + seal.Revision)
		}
		for _, file := range result.Files {
			file.TreeID, file.RepositoryID, file.RepositoryName = tree.ID, tree.RepositoryID, tree.Name
			file.BaseCommit, file.Revision = seal.BaseCommit, seal.Revision
			file.Key = hash(string(tree.ID) + "\x00" + file.Key)
			changes.Files = append(changes.Files, file)
		}
		changes.Partial = changes.Partial || result.Partial
	}
	changes.Partial = changes.Partial || !complete
	return changes, complete
}

func saveWorktreeResult(tx domain.Transaction, t domain.Turn, project domain.Project, tree worktreeRun, seal domain.WorktreeSeal) error {
	if seal.Revision == "" {
		return nil
	}
	if err := insertWorktreeSeal(tx, t, tree, seal); err != nil {
		return err
	}
	if tree.continuation == nil {
		return nil
	}
	source := tree.artifactSource(project)
	if source.PreviousRootKey != "" {
		if err := tx.LinkArtifactRoots(t, source.RootKey, source.PreviousRootKey); err != nil {
			return err
		}
	}
	link := map[string]string{"source_revision": tree.previousRevision, "attempt_id": string(tree.treeID), "revision": seal.Revision}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: t.MemberID, Type: "worktree_continued",
		EntityType: "worktree", EntityID: tree.previousWorktree, Payload: auditPayload(link), CreatedAt: now()})
}

func repositoryReceipt(receipt *domain.ExecutionReceipt) bool {
	return receipt != nil && receipt.BoundaryEnforcement == domain.BoundaryEnforced && receipt.AcceptedAt != nil && receipt.FinishedAt != nil &&
		receipt.NativeWorker == nil && receipt.WorktreeVolumeLease == nil
}

func requireRepositorySeals(r domain.Reader, task domain.Task, a domain.Attempt) error {
	if len(task.RepositoryIDs) != len(a.RepositoryWorktrees) || a.Worktree == nil {
		return domain.PreconditionFailed
	}
	for i, tree := range a.RepositoryWorktrees {
		if tree.RepositoryID != task.RepositoryIDs[i] || (tree.ID == a.ID) != (i == 0) || tree.Worktree == nil {
			return domain.PreconditionFailed
		}
		seal, err := r.WorktreeSeal(a.ProjectID, tree.ID)
		if err != nil {
			return err
		}
		if seal.Revision == "" || seal.BaseCommit != tree.Worktree.BaseCommit || seal.Tree == "" ||
			seal.Revision != worktreeRevision(tree.ID, workspacefs.WorktreePreview{Branch: seal.Branch, BaseCommit: seal.BaseCommit, Tree: seal.Tree}) {
			return domain.PreconditionFailed
		}
	}
	return nil
}
