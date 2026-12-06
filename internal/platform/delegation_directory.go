package platform

import (
	"errors"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func bindDelegationDirectory(r domain.Reader, owner access, in domain.DelegationDirectoryInput) (domain.DelegationDirectoryRead, domain.ExecutionNodeID, NodeRoot, error) {
	var out domain.DelegationDirectoryRead
	if in.GrantID == "" || in.Path == "" {
		return out, "", NodeRoot{}, domain.Invalid
	}
	if err := requireActiveScope(r, owner.turn.Scope); err != nil {
		return out, "", NodeRoot{}, err
	}
	grant, err := authorizedGrant(r, owner, in.GrantID, false)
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
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return out, "", NodeRoot{}, domain.PreconditionFailed
	}
	for _, credential := range protected {
		overlap, err := credentialDirectoryOverlap(local, identity, credential)
		if err != nil {
			return out, "", NodeRoot{}, domain.PreconditionFailed
		}
		if overlap {
			return out, "", NodeRoot{}, domain.Forbidden
		}
	}
	out = domain.DelegationDirectoryRead{DelegationDirectoryInput: in, ParentRoot: parent.Path, ParentKey: parent.ResourceKey, RootKey: key}
	return out, grant.NodeID, NodeRoot{Path: filepath.Join(parent.Path, filepath.FromSlash(in.Path)),
		LocalPath: local, ResourceKey: key, Identity: identity}, nil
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
	if d.DirectoryRead == nil || d.Status != "active" {
		return "", NodeRoot{}, domain.Forbidden
	}
	if err := delegationOwnerReady(r, task, d); err != nil {
		return "", NodeRoot{}, err
	}
	attempt, err := r.Attempt(d.ProjectID, d.AuthorAttemptID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	turn, err := r.Turn(d.AuthorTurnID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if attempt.TurnID != turn.ID || attempt.TaskID != d.TaskID || attempt.TaskRevision != d.TaskRevision ||
		attempt.AssignmentID != d.AssignmentID || turn.Scope != d.Scope || turn.MemberID != d.OwnerMemberID {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	owner, err := r.Member(d.Scope, d.OwnerMemberID)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if owner.Status != domain.MemberActive {
		return "", NodeRoot{}, domain.Forbidden
	}
	current, node, root, err := bindDelegationDirectory(r, access{task: task, attempt: attempt, turn: turn, member: owner},
		d.DirectoryRead.DelegationDirectoryInput)
	if err != nil {
		return "", NodeRoot{}, err
	}
	if current != *d.DirectoryRead {
		return "", NodeRoot{}, domain.PreconditionFailed
	}
	return node, root, nil
}
