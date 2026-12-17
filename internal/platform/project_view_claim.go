package platform

import (
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func claimProjectView(tx domain.Transaction, turn domain.Turn, work workspacefs.NativeInventoryRoot) error {
	current, err := tx.Turn(turn.ID)
	if err != nil {
		return err
	}
	if current.Scope != turn.Scope || current.MemberID != turn.MemberID || current.ClaimToken != turn.ClaimToken ||
		current.SessionID != turn.SessionID || current.WakeupID != turn.WakeupID || current.DeliveryID != turn.DeliveryID ||
		current.TaskID != "" || current.State != domain.RunStarting || current.CancelRequestedAt != nil {
		return domain.PreconditionFailed
	}
	project, err := tx.Project(current.ProjectID)
	if err != nil {
		return err
	}
	node, err := tx.DefaultExecutionNode()
	if err != nil {
		return err
	}
	if project.NodeID != node {
		return domain.PreconditionFailed
	}
	source, err := checkedNodeRoot(localNodeRoot, project.RootPath, project.RootResourceKey)
	if err != nil {
		return err
	}
	dir, err := checkedNodeRoot(localNodeRoot, work.Path, work.ResourceKey)
	if err != nil {
		return err
	}
	if dir.ResourceKey == source.ResourceKey || containsPath(dir.Path, source.Path) || containsPath(source.Path, dir.Path) {
		return domain.Conflict
	}
	root := domain.TurnExecutionRoot{TurnID: current.ID, Scope: current.Scope, MemberID: current.MemberID, NodeID: node,
		SourceRootID: project.ID, ResourceKey: dir.ResourceKey, ResolvedRoot: dir.Path, CreatedAt: current.CreatedAt}
	shared := root
	shared.ResourceKey, shared.ResolvedRoot, shared.SharedSource = source.ResourceKey, source.Path, true
	if err := rejectOverlappingExecutionRoots(tx, []domain.TurnExecutionRoot{root, shared}); err != nil {
		return err
	}
	if err := tx.InsertClaim(domain.ResourceClaim{Key: root.ResourceKey, Scope: root.Scope, TurnID: root.TurnID,
		MemberID: root.MemberID, CreatedAt: root.CreatedAt}); err != nil {
		return err
	}
	return tx.InsertTurnExecutionRoot(root)
}
