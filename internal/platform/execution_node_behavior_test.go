package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
	"agentworkspace/internal/workspacefs"
)

const nodeBehaviorResourceKey = "workspace:100:200"

type nodeReconcileProbeKey struct{}

type nodeBehaviorProvider struct {
	testProvider
	reconcileInspections atomic.Int32
}

func (p *nodeBehaviorProvider) Inspect(ctx context.Context, providerID string, process domain.ProcessIdentity) (domain.ProcessState, error) {
	if ctx.Value(nodeReconcileProbeKey{}) == true {
		p.reconcileInspections.Add(1)
	}
	return p.testProvider.Inspect(ctx, providerID, process)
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
			ProjectInput: domain.ProjectInput{Name: suffix, RootPath: "/repo"}, RootResourceKey: nodeBehaviorResourceKey, CreatedAt: time.Now().UTC()})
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

func awaitNodeBehaviorUnknown(t *testing.T, f fixture, events <-chan domain.Event, started <-chan domain.ExecutionIdentity) domain.ExecutionIdentity {
	t.Helper()
	var claimed domain.ID
	deadline := time.After(4 * time.Second)
	for claimed == "" {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("执行认领前事件流已关闭")
			}
			if event.Type == domain.EventTurn {
				claimed = event.EntityID
			}
		case <-deadline:
			t.Fatal("未收到本频道的执行认领事件")
		}
	}
	var id domain.ExecutionIdentity
	select {
	case id = <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("execution node did not receive the authorized work")
	}
	if claimed != id.TurnID {
		t.Fatal("节点的执行身份与已认领的轮次不一致")
	}
	if id.ProjectID != f.scope.ProjectID || id.ChannelID != f.scope.ChannelID || id.AttemptID == "" {
		t.Fatalf("节点收到的范围 %+v 或执行记录 %s 不符，预期范围 %+v", id.Scope, id.AttemptID, f.scope)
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
	eventsA := consoleEvents(t, a, a.scope)
	_, sourceA := a.startCodingTask(t, memberA)
	if sourceA.NodeID != nodeA || sourceA.ResolvedRoot != "/repo" || sourceA.ResourceKey != nodeBehaviorResourceKey {
		t.Fatalf("node A source: %+v", sourceA)
	}
	idA := awaitNodeBehaviorUnknown(t, a, eventsA, startedA)
	aliasEvents := consoleEvents(t, alias, alias.scope)
	aliasTask, aliasSource := alias.startCodingTask(t, memberAlias)
	sharedTask, _ := shared.startCodingTask(t, memberShared)
	eventsB := consoleEvents(t, b, b.scope)
	_, sourceB := b.startCodingTask(t, memberB)
	if aliasSource.ResolvedRoot != sourceA.ResolvedRoot || aliasSource.NodeID != sourceA.NodeID ||
		aliasSource.ResourceKey != sourceA.ResourceKey || sourceB.NodeID != nodeB || sourceB.ResolvedRoot != sourceA.ResolvedRoot ||
		sourceB.ResourceKey != sourceA.ResourceKey {
		t.Fatalf("expected scoped aliases and matching cross-node resource keys: A=%+v alias=%+v B=%+v", sourceA, aliasSource, sourceB)
	}
	idB := awaitNodeBehaviorUnknown(t, b, eventsB, startedB)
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
	reconcileCtx := context.WithValue(ctx, nodeReconcileProbeKey{}, true)
	_, err = s.ReconcileAttempt(reconcileCtx, idA.ProjectID, idA.AttemptID, in, key("node-a-still-running"))
	if gotA, gotB := providerA.reconcileInspections.Load(), providerB.reconcileInspections.Load(); gotA != 1 || gotB != 0 {
		t.Fatalf("手动对账的 Inspect 次数为 A=%d B=%d，预期 A=1 B=0", gotA, gotB)
	}
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("reconciliation accepted node B's absent process for node A: %v", err)
	}
	assertNodeBehaviorClaim(t, a, idA, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)

	providerA.inspect.Store(domain.ProcessAbsent)
	if data, err := os.ReadFile(filepath.Join(rootA, "note.txt")); err != nil || string(data) != after {
		t.Fatal("未保留节点甲的原生编辑")
	}
	if data, err := os.ReadFile(filepath.Join(rootB, "note.txt")); err != nil || string(data) != other {
		t.Fatal("其他执行节点受到影响")
	}
	reconciled, err := s.ReconcileAttempt(ctx, idA.ProjectID, idA.AttemptID, in, key("node-a-exit-confirmed"))
	if err != nil || reconciled.AuditID == "" || reconciled.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("node A confirmation: %+v, %v", reconciled, err)
	}
	if claims := nodeBehaviorClaims(t, a, idA.TurnID); len(claims) != 0 {
		t.Fatalf("node A's reconciled run still owns claims: %+v", claims)
	}
	idAlias := awaitNodeBehaviorUnknown(t, alias, aliasEvents, startedA)
	assertNodeBehaviorClaim(t, alias, idAlias, nodeA)
	assertNodeBehaviorClaim(t, b, idB, nodeB)
}
