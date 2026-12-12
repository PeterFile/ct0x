package platform

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func delegationRootGrant(r domain.Reader, owner access, id domain.ID, writable, requireClaim bool) (domain.WorkspaceGrant, error) {
	var g domain.WorkspaceGrant
	if id == "" || owner.task.Mandate == nil || owner.attempt.ID == "" || !slices.Contains(owner.task.Mandate.GrantIDs, id) {
		return g, domain.Forbidden
	}
	if writable && (!owner.task.WorkspaceWrite || owner.policy.Tier != domain.AuthorizedWrite || !owner.policy.AllowWorkspaceChanges) {
		return g, domain.Forbidden
	}
	g, err := r.Grant(owner.turn.Scope, id)
	if err != nil {
		return g, err
	}
	if g.TaskOnly {
		return g, domain.Problem{Code: domain.Forbidden, Message: "当前项目访问仅限本任务负责人，委派时请使用获准的成果版本。"}
	}
	if !usableGrant(g, owner.member.ID, writable) {
		return g, domain.Forbidden
	}
	if owner.attempt.Worktree != nil {
		if owner.attempt.Worktree.State != domain.WorktreeActive {
			return g, domain.PreconditionFailed
		}
		project, err := r.Project(owner.turn.ProjectID)
		if err != nil {
			return g, err
		}
		if g.ResolvedRoot == project.RootPath {
			root, err := resolveExecutionRoot(r, project.NodeID, owner.attempt.Worktree.Path)
			if err != nil || root.Path != owner.attempt.Worktree.Path {
				return g, domain.PreconditionFailed
			}
			g.ResolvedRoot, g.ResourceKey = root.Path, root.ResourceKey
		}
	}
	if requireClaim {
		claims, err := r.Claims(owner.turn.ID)
		if err != nil {
			return g, err
		}
		for _, claim := range claims {
			if claim.NodeID == g.NodeID && claim.Key == g.ResourceKey && claim.AttemptID == owner.attempt.ID {
				return g, nil
			}
		}
		return g, domain.Forbidden
	}
	return g, nil
}

func checkDelegationCredentialOverlap(local string, identity os.FileInfo) error {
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

func bindDelegationDirectory(r domain.Reader, owner access, in domain.DelegationDirectoryInput, writable bool) (domain.DelegationDirectoryRead, domain.ExecutionNodeID, NodeRoot, error) {
	var out domain.DelegationDirectoryRead
	if in.GrantID == "" || in.Path == "" {
		return out, "", NodeRoot{}, domain.Invalid
	}
	if err := requireActiveScope(r, owner.turn.Scope); err != nil {
		return out, "", NodeRoot{}, err
	}
	if owner.delegation != nil {
		parentDir := owner.delegation.Directory()
		if parentDir == nil || owner.delegation.Status != "active" {
			return out, "", NodeRoot{}, domain.Forbidden
		}
		if writable && !parentDir.Writable {
			return out, "", NodeRoot{}, domain.Forbidden
		}
		if in.GrantID != owner.delegation.ID {
			return out, "", NodeRoot{}, domain.Forbidden
		}
		node, parentRoot, err := activeDelegationDirectory(r, owner.task, *owner.delegation)
		if err != nil {
			return out, "", NodeRoot{}, err
		}
		handle, err := workspacefs.Open(parentRoot.LocalPath, parentRoot.Identity)
		if err != nil {
			return out, "", NodeRoot{}, domain.PreconditionFailed
		}
		defer handle.Close()
		local, key, identity, err := handle.ResolveDirectory(in.Path)
		if err != nil {
			return out, "", NodeRoot{}, domain.PreconditionFailed
		}
		if !containsPath(parentRoot.LocalPath, local) {
			return out, "", NodeRoot{}, domain.PreconditionFailed
		}
		contained, err := hasPhysicalAncestor(local, parentRoot.Identity)
		if err != nil || !contained {
			return out, "", NodeRoot{}, domain.PreconditionFailed
		}
		if err := checkDelegationCredentialOverlap(local, identity); err != nil {
			return out, "", NodeRoot{}, err
		}
		combinedRel := path.Join(parentDir.Path, path.Clean(in.Path))
		if combinedRel == "" || combinedRel == ".." || len(combinedRel) >= 3 && combinedRel[:3] == "../" {
			return out, "", NodeRoot{}, domain.Invalid
		}
		resolved := filepath.Join(parentRoot.Path, filepath.FromSlash(in.Path))
		out = domain.DelegationDirectoryRead{
			DelegationDirectoryInput: domain.DelegationDirectoryInput{GrantID: parentDir.GrantID, Path: combinedRel},
			ParentRoot:               parentDir.ParentRoot,
			ParentKey:                parentDir.ParentKey,
			RootKey:                  key,
			ResolvedRoot:             resolved,
			NodeID:                   node,
			Writable:                 writable,
		}
		return out, node, NodeRoot{Path: resolved, LocalPath: local, ResourceKey: key, Identity: identity}, nil
	}
	grant, err := delegationRootGrant(r, owner, in.GrantID, writable, writable)
	if err != nil {
		return out, "", NodeRoot{}, err
	}
	parent, err := checkedGrantRoot(r, grant)
	if err != nil {
		return out, "", NodeRoot{}, err
	}
	handle, err := workspacefs.Open(parent.LocalPath, parent.Identity)
	if err != nil {
		return out, "", NodeRoot{}, domain.PreconditionFailed
	}
	defer handle.Close()
	local, key, identity, err := handle.ResolveDirectory(in.Path)
	if err != nil {
		return out, "", NodeRoot{}, domain.PreconditionFailed
	}
	if err := checkDelegationCredentialOverlap(local, identity); err != nil {
		return out, "", NodeRoot{}, err
	}
	resolved := filepath.Join(parent.Path, filepath.FromSlash(in.Path))
	out = domain.DelegationDirectoryRead{
		DelegationDirectoryInput: in,
		ParentRoot:               parent.Path,
		ParentKey:                parent.ResourceKey,
		RootKey:                  key,
		ResolvedRoot:             resolved,
		NodeID:                   grant.NodeID,
		Writable:                 writable,
	}
	return out, grant.NodeID, NodeRoot{Path: resolved, LocalPath: local, ResourceKey: key, Identity: identity}, nil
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

func activeDelegationDirectory(r domain.Reader, task domain.TaskDetails, d domain.WorkDelegation) (domain.ExecutionNodeID, NodeRoot, error) {
	if d.Directory() == nil || d.Status != "active" {
		return "", NodeRoot{}, domain.Forbidden
	}
	p, err := policy(r, d.Scope)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if !preparationAllowed(p) {
		return "", NodeRoot{}, domain.Forbidden
	}
	chain, err := delegationLineage(r, d)
	if err != nil {
		return "", NodeRoot{}, err
	}
	for _, item := range chain {
		if item.Status != "active" {
			return "", NodeRoot{}, domain.PreconditionFailed
		}
		if item.TaskID != task.ID || item.TaskRevision != task.Revision ||
			task.Assignment == nil || item.AssignmentID != task.Assignment.ID ||
			task.Mandate == nil || item.MandateID != task.Mandate.ID ||
			item.AuthorityGeneration != task.Mandate.AuthorityGeneration {
			return "", NodeRoot{}, domain.PreconditionFailed
		}
		delegator, err := r.Member(item.Scope, item.DirectDelegator())
		if err != nil {
			return "", NodeRoot{}, err
		}
		delegate, err := r.Member(item.Scope, item.DelegateMemberID)
		if err != nil {
			return "", NodeRoot{}, err
		}
		if delegator.Status != domain.MemberActive || delegate.Status != domain.MemberActive {
			return "", NodeRoot{}, domain.Forbidden
		}
	}
	if err := delegationLineageReady(r, task, chain); err != nil {
		return "", NodeRoot{}, err
	}
	root := chain[0]
	rootDir := root.Directory()
	if rootDir == nil || root.AuthorAttemptID == "" {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	rootAttempt, err := r.Attempt(root.ProjectID, root.AuthorAttemptID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	rootTurn, err := r.Turn(root.AuthorTurnID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if rootAttempt.TurnID != rootTurn.ID || rootAttempt.TaskID != root.TaskID || rootAttempt.TaskRevision != root.TaskRevision ||
		rootAttempt.AssignmentID != root.AssignmentID || rootTurn.Scope != root.Scope || rootTurn.MemberID != root.OwnerMemberID {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	owner, err := r.Member(root.Scope, root.OwnerMemberID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if owner.Status != domain.MemberActive {
		return "", NodeRoot{}, domain.Forbidden
	}
	grant, err := delegationRootGrant(r, access{task: task, attempt: rootAttempt, turn: rootTurn, member: owner, policy: p}, rootDir.GrantID, rootDir.Writable, false)
	if err != nil {
		return "", NodeRoot{}, err
	}
	grantRoot, err := checkedGrantRoot(r, grant)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if grantRoot.Path != rootDir.ParentRoot || grantRoot.ResourceKey != rootDir.ParentKey {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	handle, err := workspacefs.Open(grantRoot.LocalPath, grantRoot.Identity)
	if err != nil {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	defer handle.Close()
	prevRoot := grantRoot
	prevWritable := rootDir.Writable
	for i, item := range chain {
		dir := item.Directory()
		if dir == nil {
			return "", NodeRoot{}, domain.Forbidden
		}
		if dir.Writable && !prevWritable {
			return "", NodeRoot{}, domain.Forbidden
		}
		if dir.GrantID != rootDir.GrantID || dir.ParentRoot != grantRoot.Path || dir.ParentKey != grantRoot.ResourceKey ||
			(dir.NodeID != "" && dir.NodeID != grant.NodeID) {
			return "", NodeRoot{}, domain.PreconditionFailed
		}
		local, key, identity, err := handle.ResolveDirectory(dir.Path)
		if err != nil {
			return "", NodeRoot{}, domain.PreconditionFailed
		}
		resolved := filepath.Join(grantRoot.Path, filepath.FromSlash(dir.Path))
		if resolved != dir.ResolvedRoot || key != dir.RootKey {
			return "", NodeRoot{}, domain.PreconditionFailed
		}
		if err := checkDelegationCredentialOverlap(local, identity); err != nil {
			return "", NodeRoot{}, err
		}
		if i > 0 {
			if !containsPath(prevRoot.Path, resolved) || !containsPath(prevRoot.LocalPath, local) {
				return "", NodeRoot{}, domain.PreconditionFailed
			}
			contained, err := hasPhysicalAncestor(local, prevRoot.Identity)
			if err != nil || !contained {
				return "", NodeRoot{}, domain.PreconditionFailed
			}
		}
		prevRoot = NodeRoot{Path: resolved, LocalPath: local, ResourceKey: key, Identity: identity}
		prevWritable = dir.Writable
	}
	return grant.NodeID, prevRoot, nil
}
