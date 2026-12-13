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
)

func TestWorkspaceMCPReadsBothPagesOnTheGrantedExecutionNode(t *testing.T) {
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
	const nodeA, nodeB domain.ExecutionNodeID = "read-node-a", "read-node-b"
	if err := db.Update(ctx, func(tx domain.Transaction) error {
		if err := tx.InsertExecutionNode(nodeA); err != nil {
			return err
		}
		return tx.InsertExecutionNode(nodeB)
	}); err != nil {
		t.Fatal(err)
	}
	rootA, resolveA := nodeBehaviorRoot(t)
	rootB, resolveB := nodeBehaviorRoot(t)
	execA := &testProvider{runs: make(chan domain.RunRequest, 1)}
	execB := &testProvider{runs: make(chan domain.RunRequest, 1)}
	var rebound atomic.Bool
	var resolutions atomic.Int32
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 2,
		MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: testMessageRouter(fixtureDiscussion),
		ExecutionNodes: []platform.ExecutionNode{
			{ID: nodeA, Transport: execA, ResolveRoot: func(path string) (platform.NodeRoot, error) {
				if rebound.Load() && resolutions.Add(1) >= 3 {
					return resolveB(path)
				}
				return resolveA(path)
			}},
			{ID: nodeB, Transport: execB, ResolveRoot: resolveB},
		},
	}, db, &testProvider{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	readyA, readyB := make(chan taskRun, 1), make(chan taskRun, 1)
	finish := make(chan struct{})
	defer close(finish)
	for _, execution := range []struct {
		provider *testProvider
		ready    chan taskRun
	}{{execA, readyA}, {execB, readyB}} {
		execution.provider.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
			id, err := nodeBehaviorRun(ctx, s, req, emit)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			execution.ready <- taskRun{request: req, identity: id}
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "已读取"}, nil
		}
	}

	a := nodeBehaviorProject(t, db, s, nodeA, "read-project-a", "read-a")
	b := nodeBehaviorProject(t, db, s, nodeB, "read-project-b", "read-b")
	for _, seed := range []struct{ root, contents, entry string }{
		{rootA, "A1-only-a", "only-a.txt"}, {rootB, "B2-only-b", "only-b.txt"},
	} {
		if err := os.WriteFile(filepath.Join(seed.root, "note.txt"), []byte(seed.contents), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(seed.root, seed.entry), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(rootB, "note.txt"), filepath.Join(rootA, "ungranted-link")); err != nil {
		t.Fatal(err)
	}
	memberA := a.member(t, "读取甲", domain.Permanent)
	memberB := b.member(t, "读取乙", domain.Permanent)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_, grantA := authorizeNodeBehaviorWrite(t, a, memberA, "/repo")
	_, grantB := authorizeNodeBehaviorWrite(t, b, memberB, "/repo")
	if grantA.NodeID != nodeA || grantB.NodeID != nodeB || grantA.ResolvedRoot != grantB.ResolvedRoot || grantA.ResourceKey != grantB.ResourceKey {
		t.Fatalf("mock node grants need identical logical roots and resource keys: %+v, %+v", grantA, grantB)
	}

	wait := func(ch <-chan taskRun, scope domain.Scope) string {
		t.Helper()
		select {
		case run := <-ch:
			if run.identity.ProjectID != scope.ProjectID || run.identity.ChannelID != scope.ChannelID {
				t.Fatalf("wrong owning transport: %+v, want %+v", run.identity, scope)
			}
			return run.request.MCPToken
		case <-time.After(5 * time.Second):
			t.Fatal("node did not begin the authorized attempt")
			return ""
		}
	}
	tokenA, tokenB := wait(readyA, a.scope), wait(readyB, b.scope)
	api := libraryAPI(t, a)
	read := func(token string, in domain.ToolReadWorkspaceFileInput) (domain.ToolReadWorkspaceFileResult, error) {
		return policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, in)
	}
	list := func(token string, in domain.ToolListWorkspaceDirectoryInput) (domain.ToolListWorkspaceDirectoryResult, error) {
		return policyMCP[domain.ToolListWorkspaceDirectoryResult](t, api, token, domain.ToolListWorkspaceDirectory, in)
	}
	reads := make([]domain.ToolReadWorkspaceFileInput, 0, 2)
	lists := make([]domain.ToolListWorkspaceDirectoryInput, 0, 2)
	for _, tc := range []struct {
		token                string
		grant                domain.ID
		first, second, entry string
	}{
		{tokenA, grantA.ID, "A1", "-only-a", "only-a.txt"},
		{tokenB, grantB.ID, "B2", "-only-b", "only-b.txt"},
	} {
		request := domain.ToolReadWorkspaceFileInput{ReadGrantID: tc.grant, Path: "note.txt", Length: 2}
		first, err := read(tc.token, request)
		if err != nil || first.Text == nil || *first.Text != tc.first || first.NextOffset == nil {
			t.Fatalf("first file chunk = %+v, %v, want %q", first, err, tc.first)
		}
		request.Offset, request.Revision, request.Length = first.NextOffset, first.Revision, 0
		second, err := read(tc.token, request)
		if err != nil || second.Text == nil || *second.Text != tc.second || second.NextOffset != nil || second.Revision != first.Revision {
			t.Fatalf("second file chunk = %+v, %v, want %q", second, err, tc.second)
		}
		reads = append(reads, request)

		query := domain.ToolListWorkspaceDirectoryInput{ReadGrantID: tc.grant, Limit: 1}
		page, err := list(tc.token, query)
		if err != nil || len(page.Items) != 1 || page.Items[0].Name != "note.txt" || page.NextAfter != "note.txt" {
			t.Fatalf("first directory page = %+v, %v", page, err)
		}
		query.After, query.Revision = page.NextAfter, page.Revision
		next, err := list(tc.token, query)
		if err != nil || len(next.Items) != 1 || next.Items[0].Name != tc.entry || next.Revision != page.Revision {
			t.Fatalf("directory continuation = %+v, %v, want %q", next, err, tc.entry)
		}
		lists = append(lists, query)
	}

	denyRead := func(in domain.ToolReadWorkspaceFileInput, want error) {
		t.Helper()
		if got, err := read(tokenA, in); !errors.Is(err, want) || got.Text != nil || got.Base64 != nil {
			t.Fatalf("denied file request returned %+v, %v, want %v", got, err, want)
		}
	}
	denyList := func(in domain.ToolListWorkspaceDirectoryInput, want error) {
		t.Helper()
		if got, err := list(tokenA, in); !errors.Is(err, want) || len(got.Items) != 0 {
			t.Fatalf("denied list request returned %+v, %v, want %v", got, err, want)
		}
	}
	denyRead(domain.ToolReadWorkspaceFileInput{ReadGrantID: grantB.ID, Path: "note.txt"}, domain.Forbidden)
	denyList(domain.ToolListWorkspaceDirectoryInput{ReadGrantID: grantB.ID}, domain.Forbidden)
	reads[1].ReadGrantID, lists[1].ReadGrantID = grantA.ID, grantA.ID
	denyRead(reads[1], domain.Conflict)
	denyList(lists[1], domain.Conflict)
	denyRead(domain.ToolReadWorkspaceFileInput{ReadGrantID: grantA.ID, Path: "ungranted-link"}, domain.Forbidden)
	denyList(domain.ToolListWorkspaceDirectoryInput{ReadGrantID: grantA.ID, Path: "ungranted-link"}, domain.Forbidden)

	rebound.Store(true)
	denyRead(reads[0], domain.PreconditionFailed)
	rebound.Store(false)
	if resolutions.Load() != 4 {
		t.Fatal("physical-root substitution did not reach the response fence")
	}
	resolutions.Store(0)
	rebound.Store(true)
	denyList(lists[0], domain.PreconditionFailed)
	rebound.Store(false)
	if resolutions.Load() != 4 {
		t.Fatal("directory substitution did not reach the response fence")
	}

	if err := os.WriteFile(filepath.Join(rootA, "note.txt"), []byte("A1changed"), 0600); err != nil {
		t.Fatal(err)
	}
	denyRead(reads[0], domain.Conflict)
	if err := os.WriteFile(filepath.Join(rootA, "new-entry"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	denyList(lists[0], domain.Conflict)

	if _, err := s.RevokeGrant(ctx, a.scope, grantA.ID, key("revoke node a read access")); err != nil {
		t.Fatal(err)
	}
	denyRead(domain.ToolReadWorkspaceFileInput{ReadGrantID: grantA.ID, Path: "note.txt"}, domain.PreconditionFailed)
	denyRead(reads[0], domain.PreconditionFailed)
	denyList(domain.ToolListWorkspaceDirectoryInput{ReadGrantID: grantA.ID}, domain.PreconditionFailed)
	denyList(lists[0], domain.PreconditionFailed)
	if got, err := read(tokenB, domain.ToolReadWorkspaceFileInput{ReadGrantID: grantB.ID, Path: "note.txt"}); err != nil || got.Text == nil || *got.Text != "B2-only-b" {
		t.Fatalf("revoking A affected B: %+v, %v", got, err)
	}
}
