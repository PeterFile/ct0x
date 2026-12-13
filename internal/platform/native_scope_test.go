package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type nativeScopeReader struct {
	domain.Reader
	turn    domain.Turn
	wakeup  domain.Wakeup
	project domain.Project
	member  domain.Member
	task    domain.TaskDetails
	attempt domain.Attempt
	policy  domain.Policy
	grants  map[domain.ID]domain.WorkspaceGrant
	claims  []domain.ResourceClaim
	resolve func(string) (NodeRoot, error)
}

func (r nativeScopeReader) Turn(domain.ID) (domain.Turn, error) { return r.turn, nil }
func (r nativeScopeReader) Wakeup(domain.ID) (domain.Wakeup, error) {
	return r.wakeup, nil
}
func (r nativeScopeReader) Project(domain.ID) (domain.Project, error) { return r.project, nil }
func (r nativeScopeReader) Task(domain.Scope, domain.ID) (domain.TaskDetails, error) {
	return r.task, nil
}
func (r nativeScopeReader) Member(domain.Scope, domain.ID) (domain.Member, error) {
	return r.member, nil
}
func (r nativeScopeReader) TurnAttempt(domain.ID) (domain.Attempt, error) { return r.attempt, nil }
func (r nativeScopeReader) Policy(domain.Scope) (domain.Policy, error)    { return r.policy, nil }
func (r nativeScopeReader) Grant(_ domain.Scope, id domain.ID) (domain.WorkspaceGrant, error) {
	g, ok := r.grants[id]
	if !ok {
		return g, domain.NotFound
	}
	return g, nil
}
func (r nativeScopeReader) Claims(domain.ID) ([]domain.ResourceClaim, error) { return r.claims, nil }
func (r nativeScopeReader) resolveExecutionRoot(node domain.ExecutionNodeID, path string) (NodeRoot, error) {
	if node != r.project.NodeID {
		return NodeRoot{}, domain.Forbidden
	}
	if r.resolve != nil {
		return r.resolve(path)
	}
	return localNodeRoot(path)
}
func (r nativeScopeReader) DirectoryConstraintSources(domain.Scope, domain.ID) ([]domain.ContextFact, error) {
	return nil, nil
}

func newNativeScopeReader(t *testing.T) (nativeScopeReader, run) {
	t.Helper()
	resolve := func() (string, string) {
		t.Helper()
		root, key, _, err := workspacefs.ResolveRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return root, key
	}
	source, sourceKey := resolve()
	input, inputKey := resolve()
	checkout, checkoutKey := resolve()
	scope := domain.Scope{ProjectID: "project", ChannelID: "channel"}
	turn := domain.Turn{ID: "turn", Scope: scope, TaskID: "task", MemberID: "member", WakeupID: "wake", DeliveryID: "delivery",
		ClaimToken: "claim", State: domain.RunStarting}
	member := domain.Member{ID: turn.MemberID, Status: domain.MemberActive, MemberInput: domain.MemberInput{ProviderID: "pi"}}
	attempt := domain.Attempt{ID: "attempt", TurnID: turn.ID, TaskID: "task", AssignmentID: "assignment",
		TaskRevision: 1, State: domain.RunStarting, Worktree: &domain.Worktree{Path: checkout, BaseCommit: "base", State: domain.WorktreeActive}}
	wake := domain.Wakeup{ID: turn.WakeupID, Scope: scope, MemberID: member.ID, TaskID: attempt.TaskID,
		AssignmentID: attempt.AssignmentID, AttemptID: attempt.ID, DeliveryID: turn.DeliveryID,
		UseWorktree: true, BaseCommit: attempt.Worktree.BaseCommit, Reason: "start_attempt", State: domain.WakeupClaimed}
	task := domain.TaskDetails{
		Task: domain.Task{ID: attempt.TaskID, ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
			ActiveAttemptID: attempt.ID, Revision: attempt.TaskRevision, Status: domain.TaskOpen,
			TaskInput: domain.TaskInput{Kind: domain.CodingTask, WorkspaceWrite: true}},
		Mandate: &domain.Mandate{ID: "mandate", Scope: scope, TaskID: attempt.TaskID, TaskRevision: attempt.TaskRevision,
			AssigneeMemberID: member.ID, AuthorityKind: domain.PolicyAuthority, AuthorityGeneration: 1,
			PolicyRevision: 3, Status: domain.MandateActive, GrantIDs: []domain.ID{"input", "source"}},
		Assignment: &domain.Assignment{ID: attempt.AssignmentID, ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
			TaskID: attempt.TaskID, MandateID: "mandate", MemberID: member.ID, Status: domain.AssignmentActive},
	}
	project := domain.Project{ID: scope.ProjectID, NodeID: "local", ProjectInput: domain.ProjectInput{RootPath: source}}
	grants := map[domain.ID]domain.WorkspaceGrant{
		"source": {ID: "source", ResolvedRoot: source, ResourceKey: sourceKey, NodeID: project.NodeID, Status: domain.GrantActive,
			GrantInput: domain.GrantInput{MemberID: member.ID, Scope: domain.ReadWrite}},
		"input": {ID: "input", ResolvedRoot: input, ResourceKey: inputKey, NodeID: project.NodeID, Status: domain.GrantActive,
			GrantInput: domain.GrantInput{MemberID: member.ID, Scope: domain.ReadOnly}},
	}
	claim := domain.ResourceClaim{Key: checkoutKey, NodeID: project.NodeID, Scope: scope, AttemptID: attempt.ID, TurnID: turn.ID, MemberID: member.ID}
	return nativeScopeReader{
		turn: turn, wakeup: wake, member: member, task: task, attempt: attempt, project: project, grants: grants,
		policy: domain.Policy{Scope: scope, Revision: 3, PolicyInput: domain.PolicyInput{
			Enabled: true, Tier: domain.AuthorizedWrite, AllowWorkspaceChanges: true,
		}}, claims: []domain.ResourceClaim{claim},
	}, run{turn: turn, wakeup: wake, member: member, attempt: attempt}
}

func TestNativeExecutionScopeRemapsOnlyAuthorizedWorktree(t *testing.T) {
	r, job := newNativeScopeReader(t)
	scope, err := currentNativeExecutionScope(r, job)
	if err != nil || scope == nil {
		t.Fatalf("execution scope: %+v %v", scope, err)
	}
	if scope.NodeID != "local" || scope.WorkingDir != r.attempt.Worktree.Path || len(scope.Roots) != 2 {
		t.Fatalf("unexpected execution scope: %+v", scope)
	}
	wantWrite := domain.NativeExecutionRoot{GrantID: "source", ResourceKey: r.claims[0].Key, Path: r.attempt.Worktree.Path, Writable: true}
	wantRead := domain.NativeExecutionRoot{GrantID: "input", ResourceKey: r.grants["input"].ResourceKey, Path: r.grants["input"].ResolvedRoot}
	if scope.Roots[0] != wantWrite || scope.Roots[1] != wantRead {
		t.Fatalf("unexpected execution roots: %+v", scope.Roots)
	}
	r.claims[0].Key = r.grants["source"].ResourceKey
	if scope, err := currentNativeExecutionScope(r, job); scope != nil || !errors.Is(err, domain.Forbidden) {
		t.Fatalf("claim on original repository authorized worktree: %+v %v", scope, err)
	}
}

func TestNativeExecutionScopeResolvesMappedRootOnItsNode(t *testing.T) {
	r, _ := newNativeScopeReader(t)
	source := r.grants["source"]
	physical := source.ResolvedRoot
	r.project.RootPath, source.ResolvedRoot = "/repo", "/repo"
	r.resolve = func(path string) (NodeRoot, error) {
		if path != "/repo" {
			return NodeRoot{}, domain.Invalid
		}
		root, err := localNodeRoot(physical)
		root.Path = path
		return root, err
	}
	got, err := nativeExecutionRoots(r, r.project, nil, []domain.WorkspaceGrant{source}, map[string]bool{source.ResourceKey: true}, true)
	if err != nil || len(got.Roots) != 1 || got.Roots[0].Path != physical || got.WorkingDir != physical {
		t.Fatalf("mapped scope: %+v, %v", got, err)
	}
}

func TestNativeExecutionScopeUsesClaimedDirectRoot(t *testing.T) {
	r, job := newNativeScopeReader(t)
	r.attempt.Worktree, job.attempt.Worktree = nil, nil
	r.wakeup.UseWorktree, r.wakeup.BaseCommit = false, ""
	r.claims[0].Key = r.grants["source"].ResourceKey
	scope, err := currentNativeExecutionScope(r, job)
	if err != nil || scope == nil || scope.WorkingDir != r.project.RootPath || len(scope.Roots) != 2 ||
		!scope.Roots[0].Writable || scope.Roots[0].ResourceKey != r.grants["source"].ResourceKey {
		t.Fatalf("direct execution scope: %+v %v", scope, err)
	}
}

func TestNativeExecutionScopeRejectsStaleAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*nativeScopeReader)
		err    error
	}{
		{"cancelled", func(r *nativeScopeReader) { r.turn.State = domain.RunCancelRequested }, domain.PreconditionFailed},
		{"old claim token", func(r *nativeScopeReader) { r.turn.ClaimToken = "next" }, domain.PreconditionFailed},
		{"old attempt", func(r *nativeScopeReader) { r.task.ActiveAttemptID = "next" }, domain.PreconditionFailed},
		{"turn moved to another task", func(r *nativeScopeReader) { r.turn.TaskID = "other" }, domain.PreconditionFailed},
		{"mandate from another task", func(r *nativeScopeReader) { r.task.Mandate.TaskID = "other" }, domain.PreconditionFailed},
		{"mandate from another revision", func(r *nativeScopeReader) { r.task.Mandate.TaskRevision++ }, domain.PreconditionFailed},
		{"scope changed", func(r *nativeScopeReader) { r.claims[0].ChannelID = "other" }, domain.PreconditionFailed},
		{"policy changed", func(r *nativeScopeReader) { r.policy.Revision++ }, domain.PreconditionFailed},
		{"revoked input", func(r *nativeScopeReader) {
			g := r.grants["input"]
			g.Status = domain.GrantRevoked
			r.grants[g.ID] = g
		}, domain.PreconditionFailed},
		{"source grant downgraded", func(r *nativeScopeReader) {
			g := r.grants["source"]
			g.GrantInput.Scope = domain.ReadOnly
			r.grants[g.ID] = g
		}, domain.PreconditionFailed},
		{"no write claim", func(r *nativeScopeReader) { r.claims = nil }, domain.Forbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, job := newNativeScopeReader(t)
			tc.change(&r)
			if scope, err := currentNativeExecutionScope(r, job); scope != nil || !errors.Is(err, tc.err) {
				t.Fatalf("accepted stale launch authorization: %+v %v", scope, err)
			}
		})
	}
}

func TestNativeExecutionScopeRecognizesPhysicalDirectoryReplacement(t *testing.T) {
	for _, target := range []string{"worktree", "source", "input"} {
		t.Run(target, func(t *testing.T) {
			r, job := newNativeScopeReader(t)
			path := r.attempt.Worktree.Path
			if target != "worktree" {
				path = r.grants[domain.ID(target)].ResolvedRoot
			}
			old := filepath.Join(t.TempDir(), "old")
			if err := os.Rename(path, old); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			scope, err := currentNativeExecutionScope(r, job)
			if scope != nil || (!errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden)) {
				t.Fatalf("accepted different directory inode: %+v %v", scope, err)
			}
		})
	}
}

func TestNativeExecutionScopeReadOnlyCodingAndOrdinaryChat(t *testing.T) {
	r, job := newNativeScopeReader(t)
	r.task.WorkspaceWrite, r.wakeup.UseWorktree = false, false
	r.attempt.Worktree, job.attempt.Worktree, r.claims = nil, nil, nil
	scope, err := currentNativeExecutionScope(r, job)
	if err != nil || scope == nil || scope.WorkingDir != r.project.RootPath || len(scope.Roots) != 2 {
		t.Fatalf("read-only execution scope: %+v %v", scope, err)
	}
	for _, root := range scope.Roots {
		if root.Writable {
			t.Fatalf("read-only task retained write capability: %+v", root)
		}
	}

	for _, reason := range []string{"chat", delegationPrefix + "delegation", delegationReportPrefix + "report"} {
		job.wakeup.Reason = reason
		if reason == "chat" {
			job.wakeup.TaskID = ""
		} else {
			job.wakeup.TaskID = "task"
		}
		scope, err := currentNativeExecutionScope(nil, job)
		if err != nil || scope != nil {
			t.Fatalf("%s received a native scope: %+v %v", reason, scope, err)
		}
	}
}

func TestNativeExecutionScopeInvestigatesWithoutWriteOrChatAccess(t *testing.T) {
	r, job := newNativeScopeReader(t)
	r.task.Kind, r.task.WorkspaceWrite = domain.GeneralTask, false
	r.wakeup.UseWorktree = false
	r.attempt.Worktree, job.attempt.Worktree, r.claims = nil, nil, nil
	r.task.Mandate.GrantIDs = []domain.ID{"source"}
	scope, err := currentNativeExecutionScope(r, job)
	if err != nil || scope == nil || scope.WorkingDir != r.project.RootPath || len(scope.Roots) != 1 || scope.Roots[0].Writable {
		t.Fatalf("expected read-only project: %+v %v", scope, err)
	}
	grant := r.grants["source"]
	grant.Status = domain.GrantRevoked
	r.grants["source"] = grant
	if scope, err = currentNativeExecutionScope(r, job); scope != nil || !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("resumed revoked scope: %+v %v", scope, err)
	}
	r.task.Mandate.GrantIDs = nil
	if scope, err = currentNativeExecutionScope(r, job); scope != nil || err != nil {
		t.Fatalf("text work gained access: %+v %v", scope, err)
	}
}
