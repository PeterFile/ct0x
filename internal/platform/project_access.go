package platform

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func projectAccessOptions(r domain.Reader, scope domain.Scope, p domain.Policy, target routedDirectory, workers []domain.Member, write bool) ([]domain.DecisionOption, error) {
	if !target.projectRoot || target.grantID != "" || p.Enabled && p.Tier == domain.ChatOnly || write && p.Tier == domain.ReadOnlyCollab {
		return nil, nil
	}
	byMember := make(map[domain.ID][]domain.WorkspaceGrant)
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Grants(scope, q)
		if err != nil {
			return nil, err
		}
		for _, g := range page.Items {
			byMember[g.MemberID] = append(byMember[g.MemberID], g)
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	var options []domain.DecisionOption
	for _, member := range workers {
		if member.Status != domain.MemberActive || member.TaskID != "" || !policyWorkerAllowed(p, member.ID) {
			continue
		}
		var revoked []domain.ID
		var existing domain.ID
		blocked := false
		for _, g := range byMember[member.ID] {
			if g.Status == domain.GrantRevoked {
				revoked = append(revoked, g.ID)
				continue
			}
			if !g.TaskOnly || !target.matches(g) {
				blocked = true
				break
			}
			if (g.Scope == domain.ReadWrite) == write {
				existing = g.ID
			}
		}
		if blocked {
			continue
		}
		action := "只读调查"
		if write {
			action = "修改并测试"
		}
		fingerprint := routeIdentity([]any{target.nodeID, target.path, target.key, member.ID, member.MemberInput, revoked, write})
		option := domain.DecisionOption{Label: "允许 " + member.Name + " " + action + "当前项目（仅本任务）",
			Effect: "authorize_project", MemberID: member.ID, ProjectFingerprint: fingerprint, GrantID: existing}
		options = append(options, option)
		if len(options) == 6 {
			break
		}
	}
	return options, nil
}

func matchesProjectAccess(choices []domain.DecisionOption, option domain.DecisionOption) bool {
	return len(choices) == 1 && choices[0].MemberID == option.MemberID && choices[0].ProjectFingerprint == option.ProjectFingerprint &&
		(option.GrantID == "" || choices[0].GrantID == option.GrantID)
}

func handoverProjectOptions(r domain.Reader, scope domain.Scope, p domain.Policy, task domain.TaskDetails, workers []domain.Member) ([]domain.DecisionOption, error) {
	if task.Mandate == nil || len(task.Mandate.GrantIDs) != 1 {
		return nil, nil
	}
	grant, err := r.Grant(scope, task.Mandate.GrantIDs[0])
	if errors.Is(err, domain.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !grant.TaskOnly || !usableGrant(grant, task.Mandate.AssigneeMemberID, task.WorkspaceWrite) {
		return nil, nil
	}
	target := routedDirectory{projectRoot: true, nodeID: grant.NodeID, path: grant.ResolvedRoot, key: grant.ResourceKey}
	choices, err := projectAccessOptions(r, scope, p, target, workers, task.WorkspaceWrite)
	if err != nil {
		return nil, err
	}
	for i := range choices {
		choices[i].Effect = "handover"
		choices[i].Label = "确认接手并" + choices[i].Label
	}
	return choices, nil
}

func (s *Service) approveProjectAccess(tx domain.Transaction, events *[]domain.Event, p domain.Policy, d domain.Decision, source domain.Message, option domain.DecisionOption, write bool) (domain.ID, error) {
	target, err := checkedRouteDirectory(tx, d.Scope, source, write)
	if err != nil {
		return "", err
	}
	worker, err := tx.Member(d.Scope, option.MemberID)
	if err != nil {
		return "", err
	}
	choices, err := projectAccessOptions(tx, d.Scope, p, target, []domain.Member{worker}, write)
	if err != nil {
		return "", err
	}
	if !matchesProjectAccess(choices, option) {
		return "", domain.Problem{Code: domain.PreconditionFailed, Message: "项目、负责人或访问权限已变化，请重新发起请求。"}
	}
	root, err := checkedNodeRoot(func(path string) (NodeRoot, error) { return resolveExecutionRoot(tx, target.nodeID, path) }, target.path, target.key)
	if err != nil {
		return "", err
	}
	if err := s.validateNativeScopeRoots(domain.NativeExecutionScope{Roots: []domain.NativeExecutionRoot{{Path: root.LocalPath}}}, ""); err != nil {
		return "", err
	}
	if err := checkProjectCredentialOverlap(root.LocalPath, root.Identity); err != nil {
		return "", err
	}
	if choices[0].GrantID != "" {
		return choices[0].GrantID, nil
	}
	access := domain.ReadOnly
	if write {
		access = domain.ReadWrite
	}
	g := domain.WorkspaceGrant{ID: newID(), ProjectID: d.ProjectID, ChannelID: d.ChannelID,
		GrantInput:   domain.GrantInput{MemberID: worker.ID, Root: target.path, Scope: access},
		ResolvedRoot: target.path, ResourceKey: target.key, NodeID: target.nodeID, Status: domain.GrantActive, CreatedAt: now()}
	if err := tx.InsertGrant(g); err != nil {
		return "", err
	}
	if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: d.Scope, ActorID: domain.LocalUser, Type: "task_workspace_approved",
		EntityType: "workspace_grant", EntityID: g.ID, Payload: auditPayload(d.ID), CreatedAt: g.CreatedAt}); err != nil {
		return "", err
	}
	emit(events, domain.EventGrant, d.Scope, g.ID)
	return g.ID, nil
}

func revokeWorkspaceAccess(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, at time.Time) ([]domain.Turn, error) {
	if err := tx.RevokeGrant(scope, id, at); err != nil {
		return nil, err
	}
	turns, err := tx.ActiveTurns()
	if err != nil {
		return nil, err
	}
	var signals []domain.Turn
	for _, turn := range turns {
		if turn.Scope != scope || turn.TaskID == "" || turn.State == domain.RunUnknown || turn.State == domain.RunCancelRequested {
			continue
		}
		native, err := tx.NativeWorkerRecord(scope, turn.ID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, err
		}
		if !slices.ContainsFunc(native.Scope.Roots, func(root domain.NativeExecutionRoot) bool { return root.GrantID == id }) {
			roots, err := tx.TurnExecutionRoots(turn.ID)
			if err != nil {
				return nil, err
			}
			index := slices.IndexFunc(roots, func(root domain.TurnExecutionRoot) bool { return root.SourceGrantID == id })
			if index < 0 {
				continue
			}
			volume, err := readWorktreeVolume(tx, turn, roots[index].AttemptID)
			if err != nil {
				return nil, err
			}
			if volume == nil || !volume.LaunchInvoked {
				continue
			}
		}
		turn.State, turn.CancelRequestedAt, turn.UpdatedAt = domain.RunCancelRequested, &at, at
		if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
			return nil, err
		}
		if err := updateAttempt(tx, turn); err != nil {
			return nil, err
		}
		emit(events, domain.EventTurn, scope, turn.ID)
		signals = append(signals, turn)
	}
	return signals, nil
}

func checkProjectCredentialOverlap(local string, identity os.FileInfo) error {
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return domain.PreconditionFailed
	}
	for _, credential := range protected {
		overlap, err := credentialDirectoryOverlap(local, identity, credential)
		if err != nil {
			return domain.PreconditionFailed
		}
		if overlap {
			return domain.Forbidden
		}
	}
	return nil
}

func credentialDirectoryOverlap(dir string, identity os.FileInfo, protected string) (bool, error) {
	if containsPath(dir, protected) || containsPath(protected, dir) {
		return true, nil
	}
	if overlap, err := hasPhysicalAncestor(protected, identity); overlap || err != nil {
		return overlap, err
	}
	credential, err := os.Stat(protected)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !credential.IsDir() {
		return false, err
	}
	return hasPhysicalAncestor(dir, credential)
}

func hasPhysicalAncestor(path string, identity os.FileInfo) (bool, error) {
	for {
		current, err := os.Stat(path)
		if err == nil && os.SameFile(current, identity) {
			return true, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}
