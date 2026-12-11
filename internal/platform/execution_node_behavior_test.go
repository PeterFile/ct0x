package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
	"agentworkspace/internal/workspacefs"
)

const nodeBehaviorResourceKey = "workspace:100:200"

type nodeBehaviorProvider struct {
	testProvider
	inspections atomic.Int32
}

func (p *nodeBehaviorProvider) Inspect(ctx context.Context, process domain.ProcessIdentity) (domain.ProcessState, error) {
	p.inspections.Add(1)
	return p.testProvider.Inspect(ctx, process)
}

func nodeBehaviorRoot(t *testing.T) (string, func(string) (platform.NodeRoot, error)) {
	t.Helper()
	mount, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(mount, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("repo", filepath.Join(mount, "alias")); err != nil {
		t.Fatal(err)
	}
	return repo, func(path string) (platform.NodeRoot, error) {
		if path != "/repo" && path != "/alias" {
			return platform.NodeRoot{}, domain.Invalid
		}
		local, _, identity, err := workspacefs.ResolveRoot(filepath.Join(mount, path[1:]))
		if err != nil {
			return platform.NodeRoot{}, err
		}
		if local != repo {
			return platform.NodeRoot{}, domain.PreconditionFailed
		}
		return platform.NodeRoot{Path: "/repo", LocalPath: local, ResourceKey: nodeBehaviorResourceKey, Identity: identity}, nil
	}
}

func nodeBehaviorProject(t *testing.T, db *store.Store, s *platform.Service, node domain.ExecutionNodeID, project domain.ID, suffix string) fixture {
	t.Helper()
	ctx := t.Context()
	err := db.Update(ctx, func(tx domain.Transaction) error {
		ws, err := tx.Workspace()
		if err != nil {
			return err
		}
		return tx.InsertProject(domain.Project{ID: project, WorkspaceID: ws.ID, NodeID: node,
			ProjectInput: domain.ProjectInput{Name: suffix, PolicyTier: domain.ChatOnly}, CreatedAt: time.Now().UTC()})
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.CreateChannel(ctx, project, domain.ChannelInput{Name: "协作"}, key("node-channel-"+suffix))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, db: db, s: s, scope: domain.Scope{ProjectID: project, ChannelID: ch.ID}}
}

func authorizeNodeBehaviorWrite(t *testing.T, f fixture, member domain.Member, root string) (domain.Task, domain.WorkspaceGrant) {
	t.Helper()
	grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member.ID, Root: root, Scope: domain.ReadWrite}, key("node write grant"))
	if err != nil {
		t.Fatal(err)
	}
	spec := fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, grant)
	spec.SpeakerNames = []string{member.Name}
	content := "请修改文件并发布结果，执行人为" + member.Name + "。"
	fixtureRoutes.Store(content, spec)
	defer fixtureRoutes.Delete(content)
	sent := f.message(t, domain.MessageInput{Content: content}, key("node write request"))
	routeMessage(t, f, sent.Message.ID, domain.MessageRouteClarification)
	decisions, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 1 {
		t.Fatalf("pending write decision: %+v, %v", decisions, err)
	}
	decision := decisions.Items[0]
	if decision.SourceMessageID != sent.Message.ID || decision.Question.RequestedTask == nil || !decision.Question.RequestedTask.WorkspaceWrite {
		t.Fatalf("write authorization for %s: %+v", sent.Message.ID, decision)
	}
	choice := grantDecisionChoice(t, &decision, grant)
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &choice}, key("node allow write")); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("approved node task: %+v, %v", tasks, err)
	}
	return tasks.Items[0], grant
}

func nodeBehaviorRun(ctx context.Context, s *platform.Service, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionIdentity, error) {
	if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
		return domain.ExecutionIdentity{}, err
	}
	at := time.Now().UTC()
	if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "node-session"}); err != nil {
		return domain.ExecutionIdentity{}, err
	}
	return s.AuthenticateMember(ctx, request.MCPToken)
}

func awaitNodeBehaviorUnknown(t *testing.T, f fixture, started <-chan domain.ExecutionIdentity) domain.ExecutionIdentity {
	t.Helper()
	var id domain.ExecutionIdentity
	select {
	case id = <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("execution node did not receive the authorized work")
	}
	if id.ProjectID != f.scope.ProjectID || id.ChannelID != f.scope.ChannelID || id.AttemptID == "" {
		t.Fatalf("node received execution for a different scope: %+v, want %+v", id, f.scope)
	}
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, id.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		return run.State == domain.RunUnknown
	})
	return id
}

func nodeBehaviorClaims(t *testing.T, f fixture, turn domain.ID) []domain.ResourceClaim {
	t.Helper()
	var claims []domain.ResourceClaim
	if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
		claims, err = r.Claims(turn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return claims
}

func assertNodeBehaviorClaim(t *testing.T, f fixture, id domain.ExecutionIdentity, node domain.ExecutionNodeID) {
	t.Helper()
	claims := nodeBehaviorClaims(t, f, id.TurnID)
	if len(claims) != 1 || claims[0].Key != nodeBehaviorResourceKey || claims[0].NodeID != node || claims[0].AttemptID != id.AttemptID {
		t.Fatalf("claims for %s: %+v, want resource %s on %s", id.TurnID, claims, nodeBehaviorResourceKey, node)
	}
}

func TestExecutionNodesIsolateClaimsAndReconcileOnOwningTransport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	const nodeA, nodeB, aliasNode domain.ExecutionNodeID = "fixture-execution-a", "fixture-execution-b", "fixture-shared-physical-node"
	if err := db.Update(ctx, func(tx domain.Transaction) error {
		for _, node := range []domain.ExecutionNodeID{nodeA, nodeB, aliasNode} {
			if err := tx.InsertExecutionNode(node); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rootA, resolveA := nodeBehaviorRoot(t)
	rootB, resolveB := nodeBehaviorRoot(t)
	providerA := &nodeBehaviorProvider{testProvider: testProvider{runs: make(chan domain.RunRequest, 3)}}
	providerB := &nodeBehaviorProvider{testProvider: testProvider{runs: make(chan domain.RunRequest, 3)}}
	providerB.inspect.Store(domain.ProcessAbsent)
	defaultProvider := &testProvider{runs: make(chan domain.RunRequest, 3)}
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 3,
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion),
		ExecutionNodes: []platform.ExecutionNode{
			{ID: nodeA, Transport: providerA, ResolveRoot: resolveA},
			{ID: nodeB, Transport: providerB, ResolveRoot: resolveB},
			{ID: aliasNode, Transport: defaultProvider, ResolveRoot: resolveA},
		},
	}, db, defaultProvider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	a := nodeBehaviorProject(t, db, s, nodeA, "node-project-a", "a")
	b := nodeBehaviorProject(t, db, s, nodeB, "node-project-b", "b")
	alias := nodeBehaviorProject(t, db, s, nodeA, "node-project-alias", "alias")
	shared := nodeBehaviorProject(t, db, s, aliasNode, "node-project-shared", "shared")
	memberA := a.member(t, "执行甲", domain.Permanent)
	memberB := b.member(t, "执行乙", domain.Permanent)
	memberAlias := alias.member(t, "别名执行", domain.Permanent)
	memberShared := shared.member(t, "物理别名执行", domain.Permanent)

	const before, after, other = "original-a", "modified-a", "independent-b"
	for _, file := range []struct{ root, content string }{{rootA, before}, {rootB, other}} {
		if err := os.WriteFile(filepath.Join(file.root, "note.txt"), []byte(file.content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	beforeHash, afterHash, otherHash := key(before).PayloadSHA256, key(after).PayloadSHA256, key(other).PayloadSHA256
	startedA := make(chan domain.ExecutionIdentity, 2)
	startedB := make(chan domain.ExecutionIdentity, 1)
	providerA.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		id, err := nodeBehaviorRun(ctx, s, request, emit)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if id.ProjectID == a.scope.ProjectID {
			if err := os.WriteFile(filepath.Join(rootA, "note.txt"), []byte(after), 0600); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			operation := domain.WorkspaceOperation{ID: "node-a-pending-write", ProjectID: id.ProjectID, ChannelID: id.ChannelID,
				TaskID: id.TaskID, TaskRevision: 1, AssignmentID: id.AssignmentID, AttemptID: id.AttemptID, TurnID: id.TurnID,
				MemberID: id.MemberID, ResourceKey: nodeBehaviorResourceKey, IdempotencyKey: "node-a-write", Path: "note.txt",
				Kind: "replace", ExpectedHash: beforeHash, AfterHash: afterHash, AfterSize: int64(len(after)), PreimageExists: true,
				PreimageHash: beforeHash, PreimageSize: int64(len(before)), Outcome: domain.OperationPending, CreatedAt: time.Now().UTC()}
			if err := db.Update(ctx, func(tx domain.Transaction) error {
				_, err := tx.SaveOperation(operation)
				return err
			}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		startedA <- id
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, nil
	}
	providerB.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		id, err := nodeBehaviorRun(ctx, s, request, emit)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		startedB <- id
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, nil
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_, grantA := authorizeNodeBehaviorWrite(t, a, memberA, "/repo")
	if grantA.NodeID != nodeA || grantA.ResolvedRoot != "/repo" || grantA.ResourceKey != nodeBehaviorResourceKey {
		t.Fatalf("node A grant: %+v", grantA)
	}
	idA := awaitNodeBehaviorUnknown(t, a, startedA)
	aliasTask, aliasGrant := authorizeNodeBehaviorWrite(t, alias, memberAlias, "/alias")
	sharedTask, _ := authorizeNodeBehaviorWrite(t, shared, memberShared, "/repo")
	_, grantB := authorizeNodeBehaviorWrite(t, b, memberB, "/repo")
	if aliasGrant.Root != "/alias" || aliasGrant.ResolvedRoot != grantA.ResolvedRoot || aliasGrant.NodeID != grantA.NodeID ||
		aliasGrant.ResourceKey != grantA.ResourceKey || grantB.NodeID != nodeB || grantB.ResolvedRoot != grantA.ResolvedRoot ||
		grantB.ResourceKey != grantA.ResourceKey {
		t.Fatalf("expected scoped aliases and matching cross-node resource keys: A=%+v alias=%+v B=%+v", grantA, aliasGrant, grantB)
	}
	idB := awaitNodeBehaviorUnknown(t, b, startedB)
	assertNodeBehaviorClaim(t, a, idA, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)
	queuedAlias, err := s.Task(ctx, alias.scope, aliasTask.ID)
	if err != nil || queuedAlias.ActiveAttemptID != "" {
		t.Fatalf("same-node alias started before release: %+v, %v", queuedAlias, err)
	}
	queuedShared, err := s.Task(ctx, shared.scope, sharedTask.ID)
	if err != nil || queuedShared.ActiveAttemptID != "" {
		t.Fatalf("different node claiming the same physical directory started before release: %+v, %v", queuedShared, err)
	}

	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := s.ReconcileAttempt(ctx, idA.ProjectID, idA.AttemptID, in, key("node-a-still-running")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("reconciliation accepted node B's absent process for node A: %v", err)
	}
	if providerA.inspections.Load() == 0 || providerB.inspections.Load() != 0 {
		t.Fatalf("wrong transport inspected: A=%d B=%d", providerA.inspections.Load(), providerB.inspections.Load())
	}
	assertNodeBehaviorClaim(t, a, idA, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)

	providerA.inspect.Store(domain.ProcessAbsent)
	_, err = s.ReconcileAttempt(ctx, idA.ProjectID, idA.AttemptID, in, key("node-a-needs-write-confirmation"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 ||
		problem.Writes[0].PreimageHash != beforeHash || problem.Writes[0].ObservedHash != afterHash {
		t.Fatalf("node A reconciliation did not require its own file evidence: %+v, %v", problem, err)
	}
	in.Mode = domain.ReconcileConfirmedWrite
	in.Confirmations = []domain.ReconcileHash{{OperationID: problem.Writes[0].OperationID,
		PreimageHash: beforeHash, PreimageExists: true, ObservedHash: otherHash, ObservedExists: true}}
	if _, err := s.ReconcileAttempt(ctx, idA.ProjectID, idA.AttemptID, in, key("node-b-file-is-not-confirmation")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatalf("reconciliation accepted the hash from node B: %v", err)
	}
	assertNodeBehaviorClaim(t, a, idA, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)

	in.Confirmations[0].ObservedHash = afterHash
	reconciled, err := s.ReconcileAttempt(ctx, idA.ProjectID, idA.AttemptID, in, key("node-a-file-confirmed"))
	if err != nil || reconciled.AuditID == "" || reconciled.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("node A confirmation: %+v, %v", reconciled, err)
	}
	if claims := nodeBehaviorClaims(t, a, idA.TurnID); len(claims) != 0 {
		t.Fatalf("node A's reconciled run still owns claims: %+v", claims)
	}
	idAlias := awaitNodeBehaviorUnknown(t, alias, startedA)
	assertNodeBehaviorClaim(t, alias, idAlias, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)
}
