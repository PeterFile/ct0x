package platform

import (
	"context"
	"os"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type referenceCopy struct {
	id         domain.ID
	name, root string
	identity   os.FileInfo
}

var staleReference = domain.Problem{Code: domain.PreconditionFailed, Message: "引用来源已变化或不可用，请重新选择文件或任务"}

func fileCopy(r domain.Reader, scope domain.Scope, id domain.ID) (referenceCopy, error) {
	project, err := r.Project(scope.ProjectID)
	if err != nil {
		return referenceCopy{}, err
	}
	name := "项目原目录"
	if id == project.ID && project.RootPath == "" {
		dir := managedProjectWorkDir(r, project)
		if dir == "" {
			return referenceCopy{}, staleReference
		}
		node, err := localNodeRoot(dir)
		if err != nil || node.LocalPath != dir {
			return referenceCopy{}, staleReference
		}
		return referenceCopy{id, "项目托管工作区", node.LocalPath, node.Identity}, nil
	}
	source := domain.ProjectRoot{NodeID: project.NodeID, ResolvedRoot: project.RootPath, ResourceKey: project.RootResourceKey}
	if id != project.ID {
		state, err := readWorktreeReview(r, scope.ProjectID, id)
		a := state.attempt
		if err != nil || !state.current() || a.ChannelID != scope.ChannelID || a.Worktree == nil || a.Worktree.State != domain.WorktreeActive {
			return referenceCopy{}, staleReference
		}
		task, err := r.Task(scope, a.TaskID)
		if err != nil || (task.ActiveAttemptID != a.ID && task.CompletedAttemptID != a.ID) {
			return referenceCopy{}, staleReference
		}
		name = "子区工作树 · " + textExcerpt(task.Title, 90) + " · " + string(id[:min(len(id), 8)])
		sourceID := project.ID
		if state.repository != nil {
			sourceID = state.repository.ID
			name = state.repository.Name + " · " + name
		}
		roots, err := r.TurnExecutionRoots(a.TurnID)
		if err != nil {
			return referenceCopy{}, err
		}
		original := a.Worktree.Path
		if state.original != nil {
			original = state.original.Path
		}
		index := slices.IndexFunc(roots, func(root domain.TurnExecutionRoot) bool {
			return root.Scope == scope && root.NodeID == project.NodeID && root.AttemptID == a.ID && root.SourceRootID == sourceID &&
				root.ResolvedRoot == original && root.DelegationID == ""
		})
		if index < 0 {
			return referenceCopy{}, staleReference
		}
		source.ResolvedRoot, source.ResourceKey = a.Worktree.Path, roots[index].ResourceKey
		if record := state.synced; record != nil {
			if record.OriginalKey != source.ResourceKey {
				return referenceCopy{}, staleReference
			}
			source.ResourceKey = record.RootKey
		}
	}
	node, err := checkedProjectRoot(r, source)
	if err != nil {
		return referenceCopy{}, staleReference
	}
	return referenceCopy{id, name, node.LocalPath, node.Identity}, nil
}

func (s *Service) ReferenceFiles(ctx context.Context, scope domain.Scope, taskID domain.ID, query string) (domain.ReferenceFiles, error) {
	copies, err := view(ctx, s, func(r domain.Reader) ([]referenceCopy, error) {
		if err := requireActiveScope(r, scope); err != nil {
			return nil, err
		}
		project, err := r.Project(scope.ProjectID)
		if err != nil {
			return nil, err
		}
		var copies []referenceCopy
		var task domain.TaskDetails
		if taskID != "" {
			task, err = r.Task(scope, taskID)
			if err != nil {
				return nil, err
			}
		}
		if len(task.RepositoryIDs) == 0 && project.RootPath != "" {
			origin, err := fileCopy(r, scope, scope.ProjectID)
			if err != nil {
				return nil, err
			}
			copies = append(copies, origin)
		} else if dir := s.projectWorkDir(project); len(task.RepositoryIDs) == 0 && dir != "" {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
				origin, err := fileCopy(r, scope, scope.ProjectID)
				if err != nil {
					return nil, err
				}
				copies = append(copies, origin)
			}
		}
		if taskID != "" {
			id := task.ActiveAttemptID
			if id == "" {
				id = task.CompletedAttemptID
			}
			if id != "" {
				a, err := r.Attempt(scope.ProjectID, id)
				if err != nil {
					return nil, err
				}
				trees := a.RepositoryWorktrees
				if len(trees) == 0 && len(task.RepositoryIDs) == 0 {
					trees = []domain.RepositoryWorktree{{ID: id, RepositoryID: scope.ProjectID, Worktree: a.Worktree}}
				}
				for _, row := range trees {
					if current := currentSync(a, row.RepositoryID); current != nil {
						row.ID, row.Worktree = current.TreeID, &current.Worktree
					}
					if row.Worktree == nil || row.Worktree.State != domain.WorktreeActive {
						continue
					}
					tree, err := fileCopy(r, scope, row.ID)
					if err != nil {
						return nil, err
					}
					copies = append(copies, tree)
				}
			}
		}
		return copies, nil
	})
	out := domain.ReferenceFiles{Items: []domain.MessageReference{}}
	if err != nil {
		return out, err
	}
	for _, copy := range copies {
		paths, partial, err := workspacefs.ReferencePaths(ctx, copy.root, copy.identity, query)
		if err != nil {
			return out, staleReference
		}
		out.Partial = out.Partial || partial
		for _, path := range paths {
			out.Items = append(out.Items, domain.MessageReference{Kind: "file", CopyID: copy.id, CopyName: copy.name, Path: path})
		}
	}
	return out, nil
}

func messageReferences(r domain.Reader, scope domain.Scope, refs []domain.MessageReference) ([]domain.MessageReference, error) {
	out := make([]domain.MessageReference, 0, len(refs))
	for _, in := range refs {
		var ref domain.MessageReference
		switch in.Kind {
		case "task":
			if in.Path != "" || in.CopyID != "" || in.TaskID == "" {
				return nil, domain.Invalid
			}
			task, err := r.Task(scope, in.TaskID)
			if err != nil || (in.Revision != 0 && task.Revision != in.Revision) {
				return nil, staleReference
			}
			ref = domain.MessageReference{Kind: "task", TaskID: task.ID, Title: textExcerpt(task.Title, 360), Revision: task.Revision, Excerpt: textExcerpt(strings.TrimSpace(task.Description+"\n"+task.Requirement), 512)}
		case "file":
			if in.TaskID != "" || in.CopyID == "" {
				return nil, domain.Invalid
			}
			copy, err := fileCopy(r, scope, in.CopyID)
			if err != nil || !workspacefs.IsReferenceFile(copy.root, copy.identity, in.Path) {
				return nil, staleReference
			}
			ref = domain.MessageReference{Kind: "file", CopyID: copy.id, CopyName: copy.name, Path: in.Path}
		default:
			return nil, domain.Invalid
		}
		if !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	return out, nil
}

func referenceRoots(r domain.Reader, scope domain.Scope, cwd string, batches ...[]domain.Message) map[domain.ID]string {
	var roots map[domain.ID]string
	for _, batch := range batches {
		for _, message := range batch {
			for _, ref := range message.References {
				if ref.Kind != "file" {
					continue
				}
				if _, seen := roots[ref.CopyID]; seen {
					continue
				}
				copy, err := fileCopy(r, scope, ref.CopyID)
				if err == nil && copy.root == cwd {
					continue
				}
				if roots == nil {
					roots = make(map[domain.ID]string)
				}
				roots[ref.CopyID] = copy.root
			}
		}
	}
	return roots
}
