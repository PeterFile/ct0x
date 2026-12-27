package platform

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const (
	liveWorkspaceSampleInterval = 500 * time.Millisecond
	liveWorkspaceSampleTimeout  = 2 * time.Second
	liveWorkspacePreviewLines   = 6
)

type liveWorkspaceChanges struct {
	service     *Service
	projectID   domain.ID
	turnID      domain.ID
	rootPath    string
	resourceKey string
	isGit       bool
	branch      string
	independent bool
	baseline    []domain.WorkspaceFileChange
	before      *workspacefs.ProjectSnapshot

	mu          sync.Mutex
	hintPath    string
	lastPatches map[string]string

	trigger  chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func (s *Service) resolveProjectWorkspaceRoot(project domain.Project) (NodeRoot, bool) {
	if project.RootPath != "" {
		node, err := s.executionNode(project.NodeID)
		if err != nil {
			return NodeRoot{}, false
		}
		root, err := checkedNodeRoot(node.ResolveRoot, project.RootPath, project.RootResourceKey)
		if err != nil || root.LocalPath == "" {
			return NodeRoot{}, false
		}
		return root, true
	}
	if project.NodeID != s.defaultNode {
		return NodeRoot{}, false
	}
	dir := s.projectWorkDir(project)
	if dir == "" {
		return NodeRoot{}, false
	}
	root, err := localNodeRoot(dir)
	if err != nil || root.LocalPath != dir {
		return NodeRoot{}, false
	}
	return root, true
}

func usesProjectGit(project domain.Project, dir string) bool {
	if project.RootPath == "" || dir == "" {
		return false
	}
	common, err := workspacefs.ProjectGitCommon(dir)
	return err == nil && common != ""
}

func (s *Service) startLiveWorkspaceChanges(ctx context.Context, job run, _ preparedRun) *liveWorkspaceChanges {
	if job.view.mode == discussionView {
		return nil
	}
	root, ok := s.resolveProjectWorkspaceRoot(job.project)
	if !ok {
		return nil
	}
	managed := job.project.RootPath == ""
	isGit := usesProjectGit(job.project, root.LocalPath)

	var branch string
	var baseline []domain.WorkspaceFileChange
	var initialPatches map[string]string
	var before *workspacefs.ProjectSnapshot
	sampleCtx, cancelSample := context.WithTimeout(ctx, liveWorkspaceSampleTimeout)
	defer cancelSample()

	if isGit {
		var err error
		branch, baseline, initialPatches, _, err = workspacefs.GitBranchChanges(sampleCtx, root.LocalPath)
		if err != nil {
			slog.Warn("未能读取实时 Git 变更基线", "turn_id", job.turn.ID, "error", err)
			baseline = nil
		}
	}
	if job.view.mode == independentView && job.view.work.Path != "" {
		var err error
		before, err = workspacefs.ObserveProject(sampleCtx, job.view.work)
		if err != nil {
			slog.Warn("未能采集副本目录实时基线", "turn_id", job.turn.ID, "error", err)
		}
	} else if !isGit {
		if job.projectBefore != nil {
			before = job.projectBefore
		} else {
			inventory := workspacefs.NativeInventoryRoot{Path: root.LocalPath, ResourceKey: root.ResourceKey}
			if s.validateProjectInventory(job.project, inventory) == nil &&
				(managed || !containsPath(s.cfg.DataDir, root.LocalPath) && !containsPath(root.LocalPath, s.cfg.DataDir)) {
				var err error
				before, err = workspacefs.ObserveProject(sampleCtx, inventory)
				if err != nil {
					slog.Warn("未能采集项目目录实时基线", "turn_id", job.turn.ID, "error", err)
				}
			}
		}
	}

	s.events.StartWorkspaceChanges(job.project.ID, job.turn.ID, job.member.ID, job.member.Name, isGit, branch, baseline)

	samplerCtx, cancel := context.WithCancel(ctx)
	tracker := &liveWorkspaceChanges{
		service:     s,
		projectID:   job.project.ID,
		turnID:      job.turn.ID,
		rootPath:    root.LocalPath,
		resourceKey: root.ResourceKey,
		isGit:       isGit,
		branch:      branch,
		independent: job.view.mode == independentView,
		baseline:    baseline,
		before:      before,
		lastPatches: initialPatches,
		trigger:     make(chan struct{}, 1),
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	s.liveChangeSamplers.Store(job.turn.ID, tracker)
	go tracker.loop(samplerCtx)
	return tracker
}

func (t *liveWorkspaceChanges) stop() {
	t.stopOnce.Do(func() {
		t.service.liveChangeSamplers.Delete(t.turnID)
		t.cancel()
		<-t.done
	})
}

func (t *liveWorkspaceChanges) signal(hint string) {
	if hint != "" {
		t.mu.Lock()
		t.hintPath = hint
		t.mu.Unlock()
	}
	select {
	case t.trigger <- struct{}{}:
	default:
	}
}

func (t *liveWorkspaceChanges) takeHint() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	hint := t.hintPath
	t.hintPath = ""
	return hint
}

func (t *liveWorkspaceChanges) setPatches(patches map[string]string) {
	t.mu.Lock()
	t.lastPatches = patches
	t.mu.Unlock()
}

func (t *liveWorkspaceChanges) patch(relPath string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastPatches == nil {
		return "", false
	}
	p, ok := t.lastPatches[relPath]
	return p, ok
}

func (t *liveWorkspaceChanges) loop(ctx context.Context) {
	defer close(t.done)
	ticker := time.NewTicker(liveWorkspaceSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.trigger:
			t.sample(ctx)
		case <-ticker.C:
			t.sample(ctx)
		}
	}
}

func (t *liveWorkspaceChanges) sample(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	hint := t.takeHint()
	sampleCtx, cancel := context.WithTimeout(ctx, liveWorkspaceSampleTimeout)
	defer cancel()

	var files []domain.WorkspaceFileChange
	var patches map[string]string
	var partial bool
	if t.independent {
		if t.before == nil {
			return
		}
		fc, p, err := t.before.Changes(sampleCtx, nil)
		if err != nil {
			return
		}
		overlay, overlayPatches := fileChangesToWorkspace(domain.RunChanges{RunID: t.turnID, Files: fc})
		partial = p
		if t.isGit {
			files, patches = mergeBaselineAndOverlay(t.baseline, overlay, overlayPatches)
		} else {
			files, patches = overlay, overlayPatches
		}
	} else if t.isGit {
		_, f, pMap, p, err := workspacefs.GitBranchChanges(sampleCtx, t.rootPath)
		if err != nil {
			return
		}
		files, patches, partial = f, pMap, p
	} else {
		if t.before == nil {
			return
		}
		fc, p, err := t.before.Changes(sampleCtx, nil)
		if err != nil {
			return
		}
		files, patches = fileChangesToWorkspace(domain.RunChanges{RunID: t.turnID, Files: fc})
		partial = p
	}
	t.setPatches(patches)
	t.service.events.UpdateWorkspaceChanges(t.projectID, t.turnID, files, hint, partial)
}

func (s *Service) signalLiveWorkspaceChanges(turnID domain.ID, hint string) {
	if raw, ok := s.liveChangeSamplers.Load(turnID); ok {
		raw.(*liveWorkspaceChanges).signal(hint)
	}
}

func (s *Service) finishLiveWorkspaceChanges(ctx context.Context, job run, finalState domain.RunState, changes domain.RunChanges) {
	tracker := job.liveChanges
	if tracker == nil {
		return
	}
	if tracker.isGit {
		sampleCtx, cancel := context.WithTimeout(ctx, liveWorkspaceSampleTimeout)
		defer cancel()
		branch, files, _, partial, err := workspacefs.GitBranchChanges(sampleCtx, tracker.rootPath)
		if err != nil {
			slog.Warn("未能读取终态 Git 变更", "turn_id", job.turn.ID, "error", err)
			if snap, ok := s.events.WorkspaceChangesSnapshot(job.project.ID); ok && snap.TurnID == job.turn.ID {
				s.events.FinishWorkspaceChanges(job.project.ID, job.turn.ID, true, tracker.branch, snap.Files, snap.Partial)
			} else {
				s.events.FinishWorkspaceChanges(job.project.ID, job.turn.ID, true, tracker.branch, nil, false)
			}
			return
		}
		s.events.FinishWorkspaceChanges(job.project.ID, job.turn.ID, true, branch, files, partial)
		return
	}
	if finalState == domain.RunUnknown && len(changes.Files) == 0 {
		if snap, ok := s.events.WorkspaceChangesSnapshot(job.project.ID); ok && snap.TurnID == job.turn.ID {
			s.events.FinishWorkspaceChanges(job.project.ID, job.turn.ID, false, "", snap.Files, snap.Partial)
			return
		}
	}
	files, _ := fileChangesToWorkspace(changes)
	s.events.FinishWorkspaceChanges(job.project.ID, job.turn.ID, false, "", files, changes.Partial)
}

func (s *Service) WorkspaceChanges(ctx context.Context, projectID domain.ID) (domain.WorkspaceChanges, error) {
	project, err := view(ctx, s, func(r domain.Reader) (domain.Project, error) {
		return r.Project(projectID)
	})
	if err != nil {
		return domain.WorkspaceChanges{}, err
	}
	empty := domain.WorkspaceChanges{ProjectID: projectID, Files: []domain.WorkspaceFileChange{}}
	if project.ArchivedAt != nil {
		return empty, nil
	}
	snap, hasSnap := s.events.WorkspaceChangesSnapshot(projectID)
	if hasSnap && snap.Live {
		return snap, nil
	}

	var rootPath string
	if root, ok := s.resolveProjectWorkspaceRoot(project); ok {
		rootPath = root.LocalPath
	} else if project.RootPath == "" {
		return empty, nil
	}

	if usesProjectGit(project, rootPath) {
		branch, files, _, partial, err := workspacefs.GitBranchChanges(ctx, rootPath)
		if err != nil {
			return domain.WorkspaceChanges{}, workspaceChangeError(err)
		}
		result := domain.WorkspaceChanges{
			ProjectID: projectID,
			IsGit:     true,
			Branch:    branch,
			Live:      false,
			Files:     files,
			Partial:   partial,
		}
		if hasSnap && !snap.Live && snap.IsGit && snap.Branch == branch {
			result.Sequence = snap.Sequence
			result.TurnID = snap.TurnID
			result.MemberID = snap.MemberID
			result.MemberName = snap.MemberName
			result.Files = mergeGitWithReverted(files, snap.Files)
		} else if hasSnap {
			result.Sequence = snap.Sequence
		}
		if result.Files == nil {
			result.Files = []domain.WorkspaceFileChange{}
		}
		return result, nil
	}

	var latestTurn domain.Turn
	var memberName string
	var runChanges domain.RunChanges
	var hasRunChanges bool
	var patches map[string]domain.WorktreeDiffPage
	err = s.read(ctx, func(r domain.Reader) error {
		var err error
		latestTurn, err = r.LatestProjectTurn(projectID)
		if err != nil {
			return err
		}
		if hasSnap && !snap.Live && snap.TurnID == latestTurn.ID {
			return nil
		}
		if member, err := r.Member(latestTurn.Scope, latestTurn.MemberID); err == nil {
			memberName = member.Name
		}
		page, err := r.Changes(domain.Scope{ProjectID: projectID}, domain.ChangesQuery{
			PageQuery: domain.PageQuery{Limit: 1},
			RunID:     latestTurn.ID,
		})
		if err != nil {
			return err
		}
		if len(page.Items) == 0 {
			return nil
		}
		runChanges = page.Items[0]
		hasRunChanges = true
		patches, err = r.RunChangePatches(projectID, latestTurn.ID)
		return err
	})
	if errors.Is(err, domain.NotFound) {
		return empty, nil
	}
	if err != nil {
		return domain.WorkspaceChanges{}, err
	}
	if hasSnap && !snap.Live && snap.TurnID == latestTurn.ID {
		return snap, nil
	}
	if !hasRunChanges {
		return domain.WorkspaceChanges{
			ProjectID:  projectID,
			IsGit:      false,
			Live:       false,
			TurnID:     latestTurn.ID,
			MemberID:   latestTurn.MemberID,
			MemberName: memberName,
			Files:      []domain.WorkspaceFileChange{},
		}, nil
	}
	files := make([]domain.WorkspaceFileChange, 0, len(runChanges.Files))
	for _, f := range runChanges.Files {
		page := patches[f.Key]
		f.Patch = page.Patch
		f.Partial = f.Partial || page.Partial
		files = append(files, workspaceFileChange(f, runChanges))
	}
	return domain.WorkspaceChanges{
		ProjectID:  projectID,
		IsGit:      false,
		Live:       false,
		TurnID:     runChanges.RunID,
		MemberID:   runChanges.MemberID,
		MemberName: runChanges.MemberName,
		Files:      files,
		Partial:    runChanges.Partial,
	}, nil
}

func (s *Service) ChangeFileContent(ctx context.Context, projectID, runID domain.ID, key string) (domain.ChangeFilePage, error) {
	if runID == "" || key == "" {
		return domain.ChangeFilePage{}, domain.Invalid
	}
	run, err := s.workspaceRun(ctx, projectID, runID)
	if err != nil {
		return domain.ChangeFilePage{}, err
	}
	if run.Source == "worktree" {
		for _, file := range run.Files {
			if file.Key == key {
				return s.worktreeChangeContent(ctx, run, file)
			}
		}
	}
	return domain.ChangeFilePage{}, domain.NotFound
}

func (s *Service) workspaceRun(ctx context.Context, projectID, runID domain.ID) (domain.RunChanges, error) {
	page, err := s.Changes(ctx, domain.Scope{ProjectID: projectID}, domain.ChangesQuery{
		PageQuery: domain.PageQuery{Limit: 1}, RunID: runID,
	})
	if err != nil {
		return domain.RunChanges{}, err
	}
	if len(page.Items) == 0 {
		return domain.RunChanges{}, domain.NotFound
	}
	return page.Items[0], nil
}

func (s *Service) worktreeChangeContent(ctx context.Context, run domain.RunChanges, file domain.FileChange) (domain.ChangeFilePage, error) {
	row := workspaceFileChange(file, run)
	if row.TreeID == "" || (file.TreeID == "") != (file.RepositoryID == "") {
		return domain.ChangeFilePage{}, domain.PreconditionFailed
	}
	page := domain.ChangeFilePage{File: &row}
	if !file.Binary && file.Type != "delete" {
		revision := file.Revision
		if file.TreeID == "" {
			revision = run.Revision
		}
		if err := s.readSealedChange(ctx, run, revision, &page); err != nil {
			return domain.ChangeFilePage{}, err
		}
	}
	patch, err := s.ChangeFile(ctx, run.ProjectID, run.RunID, file.Key)
	if err != nil {
		return domain.ChangeFilePage{}, err
	}
	page.WorktreeDiffPage = patch
	page.Partial = page.Partial || file.Partial
	return page, nil
}

func (s *Service) readSealedChange(ctx context.Context, run domain.RunChanges, revision string, page *domain.ChangeFilePage) error {
	row := page.File
	unlock := s.guardFiles("worktree:" + string(row.TreeID))
	defer unlock()
	state, err := view(ctx, s, func(r domain.Reader) (worktreeReviewState, error) {
		return readWorktreeReview(r, run.ProjectID, row.TreeID)
	})
	if err != nil {
		return ctx.Err()
	}
	var repositoryID domain.ID
	if state.repository != nil {
		repositoryID = state.repository.ID
	}
	if state.turn.ID != run.RunID || state.attempt.ID != run.AttemptID || repositoryID != row.RepositoryID {
		return domain.PreconditionFailed
	}
	if state.attempt.Worktree.State != domain.WorktreeActive || revision == "" || state.seal.Revision != revision {
		return nil
	}
	var content string
	var binary, truncated bool
	_, err = s.visitAttemptWorktree(ctx, state, false, func(preview workspacefs.WorktreePreview, diff workspacefs.WorktreeDiff) error {
		if worktreeSealFromPreview(row.TreeID, preview, state.volume) != state.seal {
			return workspacefs.ErrWorktreeReviewChanged
		}
		var err error
		content, binary, truncated, err = diff.FileContent(row.Path)
		return err
	})
	if err != nil {
		return ctx.Err()
	}
	page.Truncated = truncated
	row.Binary = binary
	if !binary {
		page.Content = &content
	}
	return nil
}

func (s *Service) WorkspaceFile(ctx context.Context, projectID domain.ID, relPath string, runID domain.ID) (domain.WorkspaceFileContent, error) {
	if relPath == "" {
		return domain.WorkspaceFileContent{}, domain.Invalid
	}
	project, err := view(ctx, s, func(r domain.Reader) (domain.Project, error) {
		return r.Project(projectID)
	})
	if err != nil {
		return domain.WorkspaceFileContent{}, err
	}
	if project.ArchivedAt != nil {
		return domain.WorkspaceFileContent{}, domain.NotFound
	}
	if !workspacefs.ValidWorkspaceFilePath(relPath) {
		return domain.WorkspaceFileContent{}, workspaceChangeError(workspacefs.ErrPath)
	}
	var root NodeRoot
	if project.RootPath != "" {
		node, err := s.executionNode(project.NodeID)
		if err != nil {
			return domain.WorkspaceFileContent{}, err
		}
		root, err = checkedNodeRoot(node.ResolveRoot, project.RootPath, project.RootResourceKey)
		if err != nil {
			return domain.WorkspaceFileContent{}, err
		}
	} else {
		var ok bool
		root, ok = s.resolveProjectWorkspaceRoot(project)
		if !ok {
			return domain.WorkspaceFileContent{}, domain.NotFound
		}
	}

	isGit := usesProjectGit(project, root.LocalPath)
	snap, hasSnap := s.events.WorkspaceChangesSnapshot(projectID)
	target := runID
	if target == "" && !isGit {
		if hasSnap && snap.Live {
			target = snap.TurnID
		} else {
			turn, err := view(ctx, s, func(r domain.Reader) (domain.Turn, error) {
				return r.LatestProjectTurn(projectID)
			})
			if err != nil && !errors.Is(err, domain.NotFound) {
				return domain.WorkspaceFileContent{}, err
			}
			target = turn.ID
		}
	}
	result := domain.WorkspaceFileContent{Path: relPath}
	found := false
	if target != "" {
		run, err := s.workspaceRun(ctx, projectID, target)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return domain.WorkspaceFileContent{}, err
		}
		var match *domain.FileChange
		for i := range run.Files {
			if run.Files[i].Path != relPath {
				continue
			}
			if match != nil {
				return domain.WorkspaceFileContent{}, domain.Problem{Code: domain.Conflict, Message: "多个仓库包含同名文件，请从对应的变更记录打开"}
			}
			match = &run.Files[i]
		}
		if match != nil && run.Source == "worktree" {
			page, err := s.worktreeChangeContent(ctx, run, *match)
			if err != nil {
				return domain.WorkspaceFileContent{}, err
			}
			result.Patch, result.Partial, result.Truncated = page.Patch, page.Partial, page.Truncated
			result.Binary, result.Deleted = page.File.Binary, page.File.Action == domain.LiveChangeDeleted
			if page.Content != nil {
				result.Content = *page.Content
			}
			return result, nil
		}
		if match != nil {
			page, err := s.ChangeFile(ctx, projectID, target, match.Key)
			if err != nil {
				return domain.WorkspaceFileContent{}, err
			}
			result.Patch, result.Partial, found = page.Patch, match.Partial || page.Partial, true
		} else if hasSnap && snap.TurnID == target && slices.ContainsFunc(snap.Files, func(f domain.WorkspaceFileChange) bool {
			return f.Path == relPath && f.Source != "worktree" && f.TreeID == "" && f.RepositoryID == ""
		}) {
			if raw, ok := s.liveChangeSamplers.Load(target); ok {
				result.Patch, found = raw.(*liveWorkspaceChanges).patch(relPath)
			}
		} else if runID != "" {
			return domain.WorkspaceFileContent{}, domain.NotFound
		}
	}
	result.Content, result.Binary, result.Deleted, result.Truncated, err = workspacefs.ReadWorkspaceFile(ctx, root.LocalPath, root.ResourceKey, relPath)
	if err != nil {
		return domain.WorkspaceFileContent{}, workspaceChangeError(err)
	}
	if !found && isGit {
		if _, files, patches, _, diffErr := workspacefs.GitBranchChanges(ctx, root.LocalPath); diffErr == nil {
			result.Patch = patches[relPath]
			for _, f := range files {
				if f.Path == relPath {
					result.Partial = f.Partial
					break
				}
			}
		}
	}
	return result, nil
}

func fileChangeAction(changeType string) domain.LiveChangeAction {
	switch changeType {
	case "add":
		return domain.LiveChangeCreated
	case "delete":
		return domain.LiveChangeDeleted
	default:
		return domain.LiveChangeEdited
	}
}

func workspaceFileChange(f domain.FileChange, run domain.RunChanges) domain.WorkspaceFileChange {
	tree := f.TreeID
	if run.Source == "worktree" && tree == "" && f.RepositoryID == "" {
		tree = run.AttemptID
	}
	var preview *domain.DiffPreview
	if !f.Binary && f.Patch != "" {
		preview = workspacefs.ExtractDiffPreview(f.Patch, liveWorkspacePreviewLines)
	}
	return domain.WorkspaceFileChange{
		Source:         run.Source,
		Key:            f.Key,
		TreeID:         tree,
		RepositoryID:   f.RepositoryID,
		RepositoryName: f.RepositoryName,
		Path:           f.Path,
		OldPath:        f.OldPath,
		Action:         fileChangeAction(f.Type),
		Additions:      f.Additions,
		Deletions:      f.Deletions,
		Binary:         f.Binary,
		Partial:        f.Partial,
		RunID:          run.RunID,
		Preview:        preview,
	}
}

func fileChangesToWorkspace(run domain.RunChanges) ([]domain.WorkspaceFileChange, map[string]string) {
	out := make([]domain.WorkspaceFileChange, 0, len(run.Files))
	patches := make(map[string]string, len(run.Files))
	for _, f := range run.Files {
		row := workspaceFileChange(f, run)
		if row.TreeID == "" && f.Patch != "" {
			patches[f.Path] = f.Patch
		}
		out = append(out, row)
	}
	return out, patches
}

func mergeBaselineAndOverlay(baseline, overlay []domain.WorkspaceFileChange, overlayPatches map[string]string) ([]domain.WorkspaceFileChange, map[string]string) {
	overByPath := make(map[string]domain.WorkspaceFileChange, len(overlay))
	for _, f := range overlay {
		overByPath[f.Path] = f
	}
	seen := make(map[string]bool, len(baseline)+len(overlay))
	merged := make([]domain.WorkspaceFileChange, 0, len(baseline)+len(overlay))
	for _, base := range baseline {
		if f, ok := overByPath[base.Path]; ok {
			merged = append(merged, f)
		} else {
			merged = append(merged, base)
		}
		seen[base.Path] = true
	}
	for _, f := range overlay {
		if !seen[f.Path] {
			merged = append(merged, f)
		}
	}
	return merged, overlayPatches
}

func mergeGitWithReverted(gitFiles, prior []domain.WorkspaceFileChange) []domain.WorkspaceFileChange {
	liveByPath := make(map[string]domain.WorkspaceFileChange, len(gitFiles))
	for _, f := range gitFiles {
		liveByPath[f.Path] = f
	}
	added := make(map[string]bool, len(gitFiles)+len(prior))
	merged := make([]domain.WorkspaceFileChange, 0, len(gitFiles)+len(prior))
	for _, prev := range prior {
		if curr, ok := liveByPath[prev.Path]; ok {
			merged = append(merged, curr)
			added[prev.Path] = true
		} else if prev.Action == domain.LiveChangeReverted {
			merged = append(merged, prev)
			added[prev.Path] = true
		}
	}
	for _, curr := range gitFiles {
		if !added[curr.Path] {
			merged = append(merged, curr)
		}
	}
	return merged
}

func workspaceChangeError(err error) error {
	switch {
	case errors.Is(err, workspacefs.ErrPath):
		return domain.Problem{Code: domain.Invalid, Message: "工作目录相对路径无效"}
	case errors.Is(err, workspacefs.ErrNotDirectory):
		return domain.Problem{Code: domain.Invalid, Message: "路径祖先不是普通目录或是符号链接"}
	case errors.Is(err, workspacefs.ErrRootChanged):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "目标目录的物理身份已有变化"}
	case errors.Is(err, workspacefs.ErrConflict):
		return domain.Problem{Code: domain.Conflict, Message: "文件内容或物理身份已改变"}
	case errors.Is(err, workspacefs.ErrWorktreeFilters):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "工作目录配置了受限的 Git 过滤器，无法读取实时变更"}
	default:
		return err
	}
}
