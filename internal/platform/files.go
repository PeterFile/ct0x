package platform

import "agentworkspace/internal/domain"

func authorizedGrant(r domain.Reader, a access, id domain.ID, write bool) (domain.WorkspaceGrant, error) {
	var g domain.WorkspaceGrant
	if id == "" || a.task.Mandate == nil || a.attempt.ID == "" || (write && !a.task.WorkspaceWrite) {
		return g, domain.Forbidden
	}
	allowed := false
	for _, grant := range a.task.Mandate.GrantIDs {
		if grant == id {
			allowed = true
			break
		}
	}
	if !allowed {
		return g, domain.Forbidden
	}
	var err error
	g, err = r.Grant(a.turn.Scope, id)
	if err != nil {
		return g, err
	}
	if !usableGrant(g, a.member.ID, write) {
		return g, domain.Forbidden
	}
	if a.attempt.Worktree != nil {
		project, err := r.Project(a.turn.ProjectID)
		if err != nil {
			return g, err
		}
		if a.attempt.Worktree.State != domain.WorktreeActive {
			return g, domain.Forbidden
		}
		if g.ResolvedRoot == project.RootPath {
			root, err := resolveExecutionRoot(r, project.NodeID, a.attempt.Worktree.Path)
			if err != nil || root.Path != a.attempt.Worktree.Path {
				return g, domain.PreconditionFailed
			}
			g.ResolvedRoot, g.ResourceKey = root.Path, root.ResourceKey
			write = true
		}
	}
	if write {
		claims, err := r.Claims(a.turn.ID)
		if err != nil {
			return g, err
		}
		for _, claim := range claims {
			if claim.NodeID == g.NodeID && claim.Key == g.ResourceKey && claim.AttemptID == a.attempt.ID {
				return g, nil
			}
		}
		return g, domain.Forbidden
	}
	return g, nil
}

func auditTurnRead(tx domain.Transaction, events *[]domain.Event, id domain.ExecutionIdentity, kind string, evidence any) error {
	event := domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID, Type: kind, EntityType: "turn", EntityID: id.TurnID,
		Payload: auditPayload(evidence), CreatedAt: now()}
	if err := tx.InsertAudit(event); err != nil {
		return err
	}
	emit(events, domain.EventTurn, id.Scope, id.TurnID)
	return nil
}
