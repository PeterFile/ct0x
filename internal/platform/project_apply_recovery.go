package platform

import (
	"context"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type projectViewRecovery struct {
	source, work domain.TurnExecutionRoot
}

func readProjectViewRecovery(r domain.Reader, turn domain.Turn) (*projectViewRecovery, error) {
	if turn.TaskID != "" {
		return nil, nil
	}
	roots, err := r.AllClaimedExecutionRoots()
	if err != nil {
		return nil, err
	}
	var view projectViewRecovery
	count := 0
	for _, root := range roots {
		if root.TurnID != turn.ID {
			continue
		}
		count++
		if root.SharedSource {
			view.source = root
		} else {
			view.work = root
		}
	}
	if !view.source.SharedSource {
		return nil, nil
	}
	if count != 2 || view.work.SourceRootID != turn.ProjectID || view.work.NodeID != view.source.NodeID ||
		view.work.MemberID != turn.MemberID || view.work.Scope != turn.Scope {
		return nil, domain.PreconditionFailed
	}
	return &view, nil
}

func (s *Service) inspectProjectReconciliation(ctx context.Context, view projectViewRecovery) (*domain.NativeReconcileReview, error) {
	dir := filepath.Join("parallel", string(view.work.TurnID))
	problem := domain.Problem{Code: domain.PreconditionFailed,
		Message: "无法核对本轮项目写入，已保留目录占用。请检查原项目和工作台数据目录下的 " + dir + "/work、" + dir + "/recovery，恢复完整记录后重试"}
	if view.work.NodeID != s.defaultNode || view.work.ResolvedRoot != filepath.Join(s.cfg.DataDir, dir, "work") {
		return nil, problem
	}
	source := workspacefs.NativeInventoryRoot{Path: view.source.ResolvedRoot, ResourceKey: view.source.ResourceKey}
	work := workspacefs.NativeInventoryRoot{Path: view.work.ResolvedRoot, ResourceKey: view.work.ResourceKey}
	review, err := workspacefs.InspectProjectApply(ctx, source, work, filepath.Join(s.cfg.DataDir, dir, "recovery"))
	if err != nil {
		return nil, problem
	}
	return review, nil
}
