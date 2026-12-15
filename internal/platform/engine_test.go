package platform_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
	"agentworkspace/internal/store"
)

type testProvider struct {
	runs    chan domain.RunRequest
	run     func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)
	inspect atomic.Value
}

var process = domain.ProcessIdentity{PID: 422, PGID: 422, StartedAt: "test-time", BootID: "test-boot"}

func (p *testProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{{ID: "test", Path: "/test", Version: "1", Install: domain.InstallPresent, Account: domain.AccountLoggedIn,
		Connectivity: domain.ConnectivityUnchecked, Capabilities: domain.AdapterCapabilities{Resume: true}, MCPToolRoute: true}}, nil
}
func (p *testProvider) Run(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	p.runs <- r
	if p.run != nil {
		return p.run(ctx, r, events)
	}
	at := time.Now().UTC()
	if err := events(domain.ProviderEvent{Process: &process}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	if err := events(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
		return domain.ExecutionReceipt{}, err
	}
	return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, Text: "已收到", NativeSessionID: "native", AcceptedAt: &at, FinishedAt: &at,
		Usage: &domain.Usage{InputTokens: 321, CacheReadTokens: 300}, FirstCallUsage: &domain.Usage{InputTokens: 123, CacheReadTokens: 100}}, nil
}
func (*testProvider) Compact(context.Context, domain.RunRequest) (domain.CompactionReceipt, error) {
	return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native"}, nil
}
func (p *testProvider) Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error) {
	if old := p.inspect.Load(); old != nil {
		return old.(domain.ProcessState), nil
	}
	return domain.ProcessMatching, nil
}
func (*testProvider) Cancel(context.Context, domain.ProcessIdentity, string) error { return nil }

func key(s string) domain.Mutation {
	return domain.Mutation{Key: s, PayloadSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(s)))}
}

type fixture struct {
	ctx           context.Context
	s             *platform.Service
	db            *store.Store
	p             *testProvider
	scope         domain.Scope
	databasePath  string
	serviceConfig platform.Config
	executor      domain.Provider
}

func newFixture(t *testing.T, adapters ...provider.AdapterDescriptor) fixture {
	t.Helper()
	return newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), "", adapters...)
}

func newFixtureWithRouter(t *testing.T, router platform.MessageRouter, projectRoot string, adapters ...provider.AdapterDescriptor) fixture {
	t.Helper()
	return newFixtureWithInvestigationClassifier(t, router, projectRoot, fixtureInvestigationClassifier{}, adapters...)
}

func newFixtureWithInvestigationClassifier(t *testing.T, router platform.MessageRouter, projectRoot string,
	classifier platform.InvestigationClassifier, adapters ...provider.AdapterDescriptor) fixture {
	t.Helper()
	dir := t.TempDir()
	if projectRoot == "" {
		projectRoot = dir
	}
	databasePath := filepath.Join(dir, "workspace.db")
	db, err := store.Open(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	p := &testProvider{runs: make(chan domain.RunRequest, 30)}
	var executor domain.Provider = p
	if len(adapters) > 0 {
		executor = newGenericEvidenceRegistry(t, p, adapters...)
	}
	config := platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 2, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath, MessageRouter: router, InvestigationClassifier: classifier}
	s, err := platform.New(config, db, executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	pr, err := s.CreateProject(ctx, domain.ProjectInput{Name: "测试", RootPath: projectRoot}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	if pr.PolicyTier != domain.ChatOnly {
		t.Fatalf("project %+v", pr)
	}
	ch, err := s.CreateChannel(ctx, pr.ID, domain.ChannelInput{Name: "群"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{ctx: ctx, s: s, db: db, p: p, scope: domain.Scope{ProjectID: pr.ID, ChannelID: ch.ID},
		databasePath: databasePath, serviceConfig: config, executor: executor}
}

func (f fixture) member(t *testing.T, name string, lifecycle domain.MemberLifecycle) domain.Member {
	t.Helper()
	m, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: name, Role: "协作", ProviderID: "test", Lifecycle: lifecycle}, key(name))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f fixture) message(t *testing.T, in domain.MessageInput, m domain.Mutation) domain.MessageResult {
	t.Helper()
	result, err := f.s.SendMessage(f.ctx, f.scope, in, m)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func nextRun(t *testing.T, p *testProvider) domain.RunRequest {
	t.Helper()
	select {
	case r := <-p.runs:
		return r
	case <-time.After(4 * time.Second):
		t.Fatal("provider run missing")
	}
	return domain.RunRequest{}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if f() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("state not reached")
}

func TestVisibilityWakeupSeparationAndMentionQuoteDeduplication(t *testing.T) {
	f := newFixture(t)
	speaker := f.member(t, "甲", domain.Permanent)
	other := f.member(t, "乙", domain.Permanent)
	speech := make(chan domain.MessageResult, 1)
	var runs atomic.Int32
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native", AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return receipt, err
		}
		if runs.Add(1) == 1 {
			identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return receipt, err
			}
			visible, err := budgetedDiscussionPost(f, identity, "public", "这是频道里的公开答复")
			if err != nil {
				return receipt, err
			}
			speech <- visible
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "请看这里", RecipientMemberIDs: []domain.ID{speaker.ID, speaker.ID}}
	first := f.message(t, in, key("direct"))
	repeat := f.message(t, in, key("direct"))
	if first.Message.ID != repeat.Message.ID || first.Message.Route == nil || first.Message.Route.Status != domain.MessageRoutePending {
		t.Fatalf("send acknowledgements = %+v, %+v", first, repeat)
	}
	if _, err := f.s.SendMessage(f.ctx, f.scope, in, domain.Mutation{Key: "direct", PayloadSHA256: key("another").PayloadSHA256}); !errors.Is(err, domain.Conflict) {
		t.Fatalf("changed retry: %v", err)
	}
	nextRun(t, f.p)
	var visible domain.MessageResult
	select {
	case visible = <-speech:
	case <-time.After(4 * time.Second):
		t.Fatal("public member response was not persisted")
	}
	if len(visible.Deliveries) != 0 || visible.Message.SenderID != speaker.ID {
		t.Fatalf("public member response: %+v", visible)
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: visible.Message.ID})
	if err != nil || len(page.Items) != 1 || page.Items[0].Content != visible.Message.Content {
		t.Fatalf("public member response history: %+v, %v", page, err)
	}
	quote := f.message(t, domain.MessageInput{Content: "甲接着说明这句话", ReplyToMessageID: visible.Message.ID,
		RecipientMemberIDs: []domain.ID{speaker.ID}}, key("quote and mention"))
	nextRun(t, f.p)
	wanted := func(id domain.ID, recipient domain.ID) {
		t.Helper()
		waitFor(t, func() bool {
			page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: id})
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != 1 || page.Items[0].Route == nil || page.Items[0].Route.Status != domain.MessageRouteResolved {
				return false
			}
			got := page.Items[0].Route.RecipientMemberIDs
			if len(got) != 1 || got[0] != recipient {
				t.Fatalf("message %s was routed to %v", id, got)
			}
			return true
		})
	}
	wanted(first.Message.ID, speaker.ID)
	wanted(quote.Message.ID, speaker.ID)
	if quote.Message.ReplyToMessageID != visible.Message.ID || quote.Message.QuoteExcerpt != visible.Message.Content {
		t.Fatalf("quote lost its original source: %+v", quote)
	}
	unaddressed, err := f.s.AgentRuns(f.ctx, f.scope, other.ID, domain.PageQuery{})
	if err != nil || len(unaddressed.Items) != 0 {
		t.Fatalf("public member response woke another member: %+v, %v", unaddressed, err)
	}
}

func TestNativeDeltaAndAcceptedUsage(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "甲", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "第一条", RecipientMemberIDs: []domain.ID{one.ID}}
	f.message(t, in, key("first"))
	first := nextRun(t, f.p)
	if first.SingleUse || first.NativeSessionID != "" || !strings.Contains(first.Prompt, "第一条") {
		t.Fatalf("first %+v", first)
	}
	waitFor(t, func() bool {
		r, err := f.s.AgentRuns(f.ctx, f.scope, one.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return len(r.Items) == 1 && r.Items[0].Receipt != nil
	})
	in.Content = "第二条"
	f.message(t, in, key("second"))
	second := nextRun(t, f.p)
	if second.SingleUse || second.NativeSessionID != "native" || second.PromptCacheKey != first.PromptCacheKey || strings.Contains(second.Prompt, "第一条") || !strings.Contains(second.Prompt, "第二条") {
		t.Fatalf("delta %+v", second)
	}
	waitFor(t, func() bool {
		r, err := f.s.AgentRuns(f.ctx, f.scope, one.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Items) != 2 || r.Items[0].Receipt == nil {
			return false
		}
		for _, run := range r.Items {
			if run.Receipt.Usage.InputTokens != 321 || run.Receipt.FirstCallUsage.CacheReadTokens != 100 {
				t.Fatalf("receipt %+v", run.Receipt)
			}
		}
		return true
	})
}

func TestCreateTaskGrantsNothingAndTemporaryLeaveHasHandover(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "甲", domain.Temporary)
	unapproved, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "待办", AssigneeMemberID: one.ID}, key("draft"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, f.scope, unapproved.ID, domain.AttemptInput{}, key("illegal")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("start %+v", err)
	}
	result := f.routedMessage(t, domain.MessageInput{Content: "请写一份报告"}, key("request"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "写一份报告", SpeakerNames: []string{one.Name}})
	if result.Decision == nil || result.Decision.Question.RequestedTask == nil {
		t.Fatalf("request %+v", result)
	}
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, result.Decision.ID, domain.AnswerInput{Version: 1, OptionIndex: &choice}, key("authorize")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, one.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("tasks %+v %v", tasks, err)
	}
	found := false
	for _, task := range tasks.Items {
		if task.ID != unapproved.ID && task.Status == domain.TaskHandoverPending {
			found = true
		}
	}
	if !found {
		t.Fatalf("tasks %+v", tasks)
	}
	d, err := f.s.PendingDecisions(f.ctx, domain.Scope{}, domain.PageQuery{})
	if err != nil || len(d.Items) != 1 || d.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("handover %+v %v", d, err)
	}
	next := f.member(t, "乙", domain.Temporary)
	decision := d.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, MemberID: next.ID, Permanent: true}, key("handover")); err != nil {
		t.Fatal(err)
	}
	assigned, err := f.s.Task(f.ctx, f.scope, decision.TaskID)
	if err != nil || assigned.Status != domain.TaskOpen || assigned.Assignment == nil || assigned.Assignment.MemberID != next.ID ||
		assigned.Mandate == nil || assigned.Mandate.AuthorityGeneration != 2 {
		t.Fatalf("reassigned %+v %v", assigned, err)
	}
	members, err := f.s.Members(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(members.Items) != 1 || members.Items[0].Lifecycle != domain.Permanent {
		t.Fatalf("promoted members %+v %v", members, err)
	}
}

func TestDiscussionOnlyUnknownReconcileChecksIdentity(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "甲", domain.Permanent)
	f.p.run = func(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		err := events(domain.ProviderEvent{Process: &process})
		return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "讨论", RecipientMemberIDs: []domain.ID{one.ID}}, key("unknown"))
	nextRun(t, f.p)
	var id domain.ID
	waitFor(t, func() bool {
		items, err := f.s.UnknownAttempts(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if len(items.Items) == 0 {
			return false
		}
		id = items.Items[0].ID
		return true
	})
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, id, in, key("reconcile")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("live reconcile %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	out, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, id, in, key("reconcile"))
	if err != nil || out.AuditID == "" || out.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("reconcile %+v %v", out, err)
	}
}

func TestArtifactConflictsPreserveVersionsAndScopes(t *testing.T) {
	f := newFixture(t)
	publish := func(in domain.PublishInput, k string) domain.ArtifactVersion {
		t.Helper()
		v, err := f.s.PublishArtifact(f.ctx, f.scope, in, key(k))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first, second, third := "base", "first update", "conflicting update"
	a := publish(domain.PublishInput{Name: "成果", Content: &first}, "one")
	b := publish(domain.PublishInput{ArtifactID: a.ArtifactID, ExpectedVersionID: a.ID, Content: &second}, "two")
	c := publish(domain.PublishInput{ArtifactID: a.ArtifactID, ExpectedVersionID: a.ID, Content: &third}, "three")
	if !b.Applied || c.Applied || c.ObservedVersionID != b.ID {
		t.Fatalf("versions %+v %+v %+v", a, b, c)
	}
	ref := domain.ArtifactRef{ArtifactID: a.ArtifactID, VersionID: c.ID}
	value, err := f.s.ArtifactContent(f.ctx, f.scope, ref)
	if err != nil || value.Content != third {
		t.Fatalf("content %+v %v", value, err)
	}
	h := sliceRoutes(t, f)
	path := versionAPI(f.scope, c)
	var conflict domain.ArtifactContent
	sliceRequest(t, h, "GET", path, nil, "", 200, &conflict)
	if conflict.Content != third || conflict.Version.ID != c.ID {
		t.Fatalf("冲突版本正文不符 %+v", conflict)
	}
	sliceRequest(t, h, "GET", strings.TrimSuffix(path, "/content")+"/diff?against="+string(b.ID), nil, "", 404, nil)
	other := f.scope
	other.ChannelID = "another-channel"
	if _, err := f.s.ArtifactContent(f.ctx, other, ref); !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross scope %v", err)
	}
}

func TestMemberBearerIsBoundToRunAndFencesAfterClose(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "甲", domain.Permanent)
	release := make(chan struct{})
	ready := make(chan struct{})
	f.p.run = func(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		close(ready)
		select {
		case <-release:
		case <-ctx.Done():
		}
		at := time.Now().UTC()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "讨论", RecipientMemberIDs: []domain.ID{one.ID}}, key("tools"))
	request := nextRun(t, f.p)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("process evidence missing")
	}
	id, err := f.s.AuthenticateMember(f.ctx, request.MCPToken)
	if err != nil || id.MemberID != one.ID || id.Scope.ChannelID != f.scope.ChannelID {
		t.Fatalf("identity %+v %v", id, err)
	}
	forged := id
	forged.ProjectID = "another"
	call := domain.MemberCall{Name: domain.ToolListMembers, Input: domain.ToolPage{}}
	if _, err := f.s.CallMemberTool(f.ctx, forged, call); !errors.Is(err, domain.Invalid) {
		t.Fatalf("forged %v", err)
	}
	if value, err := f.s.CallMemberTool(f.ctx, id, call); err != nil {
		t.Fatal(err)
	} else if data, _ := json.Marshal(value); !strings.Contains(string(data), string(one.ID)) {
		t.Fatalf("list %s", data)
	}
	close(release)
	waitFor(t, func() bool {
		_, err := f.s.AuthenticateMember(f.ctx, request.MCPToken)
		return errors.Is(err, domain.Unauthorized)
	})
}

func (f fixture) authorizeWrite(t *testing.T, member domain.Member, root string) (domain.Task, domain.WorkspaceGrant) {
	t.Helper()
	g, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: member.ID, Root: root, Scope: domain.ReadWrite}, key("write grant"))
	if err != nil {
		t.Fatal(err)
	}
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	spec := fixtureDirectoryRoute(routeproposal.RequestWork, routeproposal.WorkspaceWrite, g)
	spec.Goal = "修改文件并发布结果"
	spec.SpeakerNames = []string{member.Name}
	if project.RootPath == g.ResolvedRoot {
		spec.Target, spec.RootLabel = routeproposal.CurrentProjectRoot, ""
	}
	r := f.routedMessage(t, domain.MessageInput{Content: "请修改文件并发布结果"}, key("write request"), spec)
	if r.Decision == nil || r.Decision.Question.RequestedTask == nil || !r.Decision.Question.RequestedTask.WorkspaceWrite {
		t.Fatalf("authorization %+v", r)
	}
	choice := grantDecisionChoice(t, r.Decision, g)
	if _, err := f.s.AnswerDecision(f.ctx, r.Decision.ID, domain.AnswerInput{Version: r.Decision.Version, OptionIndex: &choice}, key("allow write")); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("tasks %+v %v", tasks, err)
	}
	return tasks.Items[0], g
}

const (
	worktreeLostConfirmation int32 = iota + 1
	worktreeLostPreparedCommit
	worktreeLostAppliedReceipt
)

type worktreeReceiptStore struct {
	domain.Store
	fail atomic.Int32
}

type worktreeReceiptTransaction struct {
	domain.Transaction
	fail *atomic.Int32
}

func (s *worktreeReceiptStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(worktreeReceiptTransaction{Transaction: tx, fail: &s.fail})
	})
}

func (tx worktreeReceiptTransaction) InsertAudit(a domain.AuditEvent) error {
	if a.Type == "worktree_application" && tx.fail.Load() != 0 {
		var application domain.WorktreeApplication
		if err := json.Unmarshal(a.Payload, &application); err != nil {
			return err
		}
		var point int32
		switch {
		case application.State == domain.WorktreeApplicationConfirmed && application.Commit == "":
			point = worktreeLostConfirmation
		case application.State == domain.WorktreeApplicationConfirmed:
			point = worktreeLostPreparedCommit
		case application.State == domain.WorktreeApplicationApplied:
			point = worktreeLostAppliedReceipt
		}
		if point != 0 && tx.fail.CompareAndSwap(point, 0) {
			return domain.Unavailable
		}
	}
	return tx.Transaction.InsertAudit(a)
}

func TestWorktreeWriteUsesPrivateAttemptRoot(t *testing.T) {
	testReviewedWorktreeApplication(t, "current")
}

func TestWorktreeApplyNewBranchKeepsSourceCheckout(t *testing.T) {
	testReviewedWorktreeApplication(t, "new_branch")
}

func testReviewedWorktreeApplication(t *testing.T, mode string) {
	t.Helper()
	f := newFixture(t)
	receipts := &worktreeReceiptStore{Store: f.db}
	config := f.serviceConfig
	config.DataDir = t.TempDir()
	service, err := platform.New(config, receipts, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "note.txt")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	runGit("config", "--local", "user.useConfigOnly", "true")
	runGit("config", "--local", "user.name", "源仓库作者")
	runGit("config", "--local", "user.email", "source@example.invalid")
	proj, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "Git", RootPath: repo}, key("git project"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := f.s.CreateChannel(f.ctx, proj.ID, domain.ChannelInput{Name: "代码联调"}, key("git chat"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: proj.ID, ChannelID: ch.ID}
	worker := f.member(t, "编码", domain.Permanent)
	task, g := f.authorizeWrite(t, worker, repo)
	a, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start worktree"))
	if err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}), make(chan struct{})
	f.p.run = func(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		if err := events(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if strings.Contains(r.CWD, "/worktrees/") {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var request domain.RunRequest
	for {
		request = nextRun(t, f.p)
		if strings.Contains(request.CWD, "/worktrees/") {
			break
		}
	}
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("worktree provider evidence missing")
	}
	id, err := f.s.AuthenticateMember(f.ctx, request.MCPToken)
	if err != nil || id.AttemptID != a.ID {
		t.Fatalf("identity %+v %v", id, err)
	}
	newText := "new contents"
	in := domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write"}, Content: newText, WriteGrantID: g.ID, Path: "note.txt", ExpectedHash: key("old").PayloadSHA256}
	call := domain.MemberCall{Name: domain.ToolWriteWorkspaceFile, Input: in, PayloadSHA256: key("write payload").PayloadSHA256}
	v, err := f.s.CallMemberTool(f.ctx, id, call)
	if err != nil {
		t.Fatal(err)
	}
	first := v.(domain.ToolWriteWorkspaceFileResult)
	replay, err := f.s.CallMemberTool(f.ctx, id, call)
	if err != nil || replay.(domain.ToolWriteWorkspaceFileResult) != first || first.OperationID == "" {
		t.Fatalf("write %+v %v", replay, err)
	}
	for path, want := range map[string]string{repo: "old", request.CWD: newText} {
		text, err := os.ReadFile(filepath.Join(path, "note.txt"))
		if err != nil || string(text) != want {
			t.Fatalf("file %q %s %v", path, text, err)
		}
	}
	read, err := f.s.CallMemberTool(f.ctx, id, domain.MemberCall{Name: domain.ToolReadWorkspaceFile, Input: domain.ToolReadWorkspaceFileInput{ReadGrantID: g.ID, Path: "note.txt"}})
	if err != nil || *read.(domain.ToolReadWorkspaceFileResult).Text != newText {
		t.Fatalf("read %+v %v", read, err)
	}
	run, err := f.s.AgentRun(f.ctx, id.TurnID)
	if err != nil || len(run.Reads) != 1 || run.Reads[0].Path != "note.txt" || run.Reads[0].SHA256 != key(newText).PayloadSHA256 ||
		run.Reads[0].GrantID != g.ID || run.Reads[0].ResourceKey == g.ResourceKey {
		t.Fatalf("workspace read evidence %+v %v", run.Reads, err)
	}
	live, err := f.s.WorktreeReview(f.ctx, proj.ID, a.ID, domain.WorktreeReviewQuery{})
	if err != nil || live.ApplyAllowed || len(live.Files) != 1 || live.Files[0].Path != "note.txt" {
		t.Fatalf("live worktree review %+v %v", live, err)
	}
	diff, err := f.s.WorktreeDiffFile(f.ctx, proj.ID, a.ID, live.Revision, live.Files[0].Key, 0, "")
	if err != nil || !strings.Contains(diff.Patch, "+"+newText) {
		t.Fatalf("live file diff %+v %v", diff, err)
	}
	close(release)
	waitFor(t, func() bool {
		result, err := f.s.AgentRun(f.ctx, id.TurnID)
		return err == nil && result.Attempt != nil && result.Attempt.State == domain.RunSucceeded
	})
	completed, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || completed.Status != domain.TaskCompleted || completed.CompletedAttemptID != a.ID ||
		completed.CompletedAt == nil || completed.Assignment != nil || completed.ActiveAttemptID != "" {
		t.Fatalf("worktree completion: %+v %v", completed.Task, err)
	}
	decisions, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 0 {
		t.Fatalf("completed work left pending decisions: %d %v", len(decisions.Items), err)
	}
	var sealed string
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		sealed, err = r.WorktreeRevision(proj.ID, completed.CompletedAttemptID)
		return err
	}); err != nil || sealed == "" || sealed != live.Revision {
		t.Fatalf("completed attempt did not retain the exact worktree: %v", err)
	}
	if text, err := os.ReadFile(filepath.Join(repo, "note.txt")); err != nil || string(text) != "old" || runGit("rev-list", "--count", "HEAD") != "1" {
		t.Fatalf("completion applied changes without a user request: %q %v", text, err)
	}
	approved, err := f.s.WorktreeReview(f.ctx, proj.ID, a.ID, domain.WorktreeReviewQuery{})
	wantAuthor := domain.WorktreeAuthor{Name: "源仓库作者", Email: "source@example.invalid"}
	if err != nil || !approved.ApplyAllowed || approved.Revision != live.Revision ||
		approved.CommitMessage != task.Title || approved.CommitAuthor != wantAuthor {
		t.Fatalf("final worktree review %+v %v", approved, err)
	}
	if mode == "new_branch" {
		verifyNewBranchApplication(t, f, receipts, proj, ch, task, a, repo, approved, runGit, newText)
		return
	}
	if mode == "three_way" || mode == "three_way_conflict" {
		verifyThreeWayApplication(t, f, receipts, proj, ch, task, a, repo, approved, runGit, newText, mode == "three_way_conflict")
		return
	}
	input := domain.WorktreeApplyInput{Revision: approved.Revision}
	name := filepath.Join(request.CWD, "note.txt")
	if err := os.WriteFile(name, []byte("changed after execution"), 0600); err != nil {
		t.Fatal(err)
	}
	pinned := domain.WorktreeReviewQuery{Revision: sealed}
	if _, err := f.s.WorktreeReview(f.ctx, proj.ID, a.ID, pinned); !errors.Is(err, domain.Conflict) {
		t.Fatalf("sealed attempt loaded different contents: %v", err)
	}
	var exported strings.Builder
	if err := f.s.WriteWorktreePatch(f.ctx, proj.ID, a.ID, approved.Revision, &exported); !errors.Is(err, domain.Conflict) || exported.Len() != 0 {
		t.Fatalf("stale review wrote patch bytes: %d %v", exported.Len(), err)
	}
	if _, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key("apply stale worktree")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("apply stale worktree = %v", err)
	}
	if err := os.WriteFile(name, []byte(newText), 0600); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(repo, "local draft.txt")
	if err := os.WriteFile(draft, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key("apply reviewed worktree")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("apply to dirty source = %v", err)
	}
	if text, err := os.ReadFile(draft); err != nil || string(text) != "keep" {
		t.Fatalf("local draft changed: %q %v", text, err)
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AW_RUN_WORKTREE_E2E") != "1" {
		refs := func() string {
			return runGit("for-each-ref", "--format=%(objectname)", "refs/agent-workspace/worktree-review/")
		}
		receipts.fail.Store(worktreeLostConfirmation)
		if _, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key("apply reviewed worktree")); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated loss of confirmation: %v", err)
		}
		if pins := refs(); pins != "" {
			t.Fatalf("Git published refs before confirmation: %q", pins)
		}
		receipts.fail.Store(worktreeLostPreparedCommit)
		if _, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key("apply reviewed worktree")); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated loss of prepared commit: %v", err)
		}
		pin := refs()
		pending, err := f.s.WorktreeReview(f.ctx, proj.ID, a.ID, domain.WorktreeReviewQuery{})
		if err != nil || pin == "" || strings.Contains(pin, "\n") || runGit("rev-list", "--count", "HEAD") != "1" ||
			!pending.ReconcileNeeded || pending.Revision != approved.Revision {
			t.Fatalf("prepared Git ref could not be reconciled: pin=%q %+v %v", pin, pending, err)
		}
		receipts.fail.Store(worktreeLostAppliedReceipt)
		if _, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key("apply reviewed worktree")); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated loss of merge receipt: %v", err)
		}
		if _, err := f.s.RevokeGrant(f.ctx, f.scope, g.ID, key("revoke after Git merge before receipt")); err != nil {
			t.Fatal(err)
		}
		pending, err = f.s.WorktreeReview(f.ctx, proj.ID, a.ID, domain.WorktreeReviewQuery{})
		if err != nil || !pending.ReconcileNeeded || pending.ApplyAllowed || pending.Revision != approved.Revision || runGit("rev-parse", "HEAD") != pin {
			t.Fatalf("lost merge receipt could not be reconciled: %+v %v", pending, err)
		}
	}
	verifyWorktreeBrowser(t, f.s, proj.Name, ch.Name, task.Title, approved.Branch, "")
	for _, attemptKey := range []string{"apply reviewed worktree", "apply reviewed worktree", "repeat applied worktree"} {
		applied, err := f.s.ApplyWorktree(f.ctx, proj.ID, a.ID, input, key(attemptKey))
		if err != nil || !applied.Applied || applied.Branch != approved.Branch {
			t.Fatalf("apply reviewed worktree %+v %v", applied, err)
		}
	}
	if text, err := os.ReadFile(filepath.Join(repo, "note.txt")); err != nil || string(text) != newText || runGit("rev-list", "--count", "HEAD") != "2" {
		t.Fatalf("merge did not apply exactly once: %q %v", text, err)
	}
	if identity := runGit("log", "-1", "--format=%an <%ae>/%cn <%ce>"); identity != "源仓库作者 <source@example.invalid>/源仓库作者 <source@example.invalid>" {
		t.Fatalf("unexpected generated commit attribution: %q", identity)
	}
	if message := runGit("log", "-1", "--format=%B"); message != task.Title {
		t.Fatalf("default commit message = %q, want task title %q", message, task.Title)
	}
	if name, email := runGit("config", "--local", "--get", "user.name"), runGit("config", "--local", "--get", "user.email"); name != "源仓库作者" || email != "source@example.invalid" {
		t.Fatalf("generated commit altered source Git identity: %q <%s>", name, email)
	}
	released, err := f.s.ReleaseWorktree(f.ctx, proj.ID, a.ID, key("release applied worktree"))
	if err != nil || released.Worktree == nil || released.Worktree.State != domain.WorktreeReleased {
		t.Fatalf("release applied worktree %+v %v", released, err)
	}
	if _, err := os.Stat(request.CWD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("applied directory retained: %v", err)
	}
}

func TestUnknownWriteUsesExactPreimageAndDiskEvidence(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	worker := f.member(t, "编码", domain.Permanent)
	_, g := f.authorizeWrite(t, worker, root)
	release := make(chan struct{})
	ready := make(chan domain.ExecutionIdentity, 1)
	f.p.run = func(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		if err := events(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, r.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if id.AttemptID != "" {
			ready <- id
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, Usage: &domain.Usage{InputTokens: 4}}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var id domain.ExecutionIdentity
	select {
	case id = <-ready:
	case <-time.After(4 * time.Second):
		t.Fatal("task attempt missing")
	}
	before, after := "previous", "new contents"
	beforeHash, afterHash := key(before).PayloadSHA256, key(after).PayloadSHA256
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte(after), 0600); err != nil {
		t.Fatal(err)
	}
	operation := domain.WorkspaceOperation{ID: "pending-write", ProjectID: id.ProjectID, ChannelID: id.ChannelID, TaskID: id.TaskID, TaskRevision: 1,
		AssignmentID: id.AssignmentID, AttemptID: id.AttemptID, TurnID: id.TurnID, MemberID: id.MemberID, ResourceKey: g.ResourceKey,
		IdempotencyKey: "write-operation", Path: "note.txt", Kind: "replace", ExpectedHash: beforeHash, AfterHash: afterHash, AfterSize: int64(len(after)),
		PreimageExists: true, PreimageHash: beforeHash, PreimageSize: int64(len(before)), Outcome: domain.OperationPending, CreatedAt: time.Now().UTC()}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { _, err := tx.SaveOperation(operation); return err }); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, id.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != domain.RunUnknown {
			return false
		}
		if run.Receipt == nil || run.Receipt.State != domain.RunSucceeded || run.Receipt.Usage.InputTokens != 4 {
			t.Fatalf("receipt %+v", run.Receipt)
		}
		return true
	})
	f.p.inspect.Store(domain.ProcessAbsent)
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	_, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("tier1"))
	var problem domain.Problem
	if !errors.As(err, &problem) || problem.Code != domain.PreconditionRequired || len(problem.Writes) != 1 ||
		problem.Writes[0].ObservedHash != afterHash || problem.Writes[0].PreimageHash != beforeHash {
		t.Fatalf("secondary evidence %+v %v", problem, err)
	}
	in.Mode = domain.ReconcileConfirmedWrite
	in.Confirmations = []domain.ReconcileHash{{OperationID: operation.ID, ObservedHash: afterHash, ObservedExists: true, PreimageHash: afterHash, PreimageExists: true}}
	if _, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("wrong")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatalf("invalid confirmation %v", err)
	}
	in.Confirmations[0].PreimageHash = beforeHash
	final, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("tier2"))
	if err != nil || final.AuditID == "" || final.Attempt.State != domain.RunFailedReconciled {
		t.Fatalf("reconcile %+v %v", final, err)
	}
	replay, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("tier2"))
	if err != nil || replay.AuditID != final.AuditID {
		t.Fatalf("replay %+v %v", replay, err)
	}
}

type archiveClockStore struct {
	domain.Store
	archive atomic.Bool
	present time.Time
}

func (s *archiveClockStore) Update(ctx context.Context, change func(domain.Transaction) error) error {
	if !s.archive.Load() {
		return s.Store.Update(ctx, change)
	}
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return change(archiveClockTransaction{Transaction: tx, present: s.present})
	})
}

type archiveClockTransaction struct {
	domain.Transaction
	present time.Time
}

func (tx archiveClockTransaction) InsertMessage(message domain.Message) (domain.Message, error) {
	message.CreatedAt = message.CreatedAt.AddDate(0, -3, -1)
	return tx.Transaction.InsertMessage(message)
}

func (tx archiveClockTransaction) SaveTask(task domain.Task) error {
	if !task.CreatedAt.Before(tx.present) {
		task.CreatedAt = task.CreatedAt.AddDate(0, -3, -1)
	}
	return tx.Transaction.SaveTask(task)
}

func TestNaturalAuthorizationRetainsScopeAcrossChannelNoise(t *testing.T) {
	f := newFixture(t)
	present := time.Now().UTC()
	archive := &archiveClockStore{Store: f.db, present: present}
	service, err := platform.New(f.serviceConfig, archive, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	owner := f.member(t, "负责人", domain.Permanent)
	successor := f.member(t, "接手成员", domain.Permanent)
	archive.archive.Store(true)
	objective := f.message(t, domain.MessageInput{Content: "目标：EXPORT-42 核对旧版 CSV",
		RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("goal")).Message
	begin := f.routedMessage(t, domain.MessageInput{Content: "按刚才讨论的开始做 EXPORT-42", ReplyToMessageID: objective.ID}, key("begin"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "核对旧版 CSV", SpeakerNames: []string{owner.Name}})
	task := approveFixtureTask(t, f, begin, "authorize scoped work")
	const compatibility = "必须兼容旧版 CSV"
	const workaround = "临时切换旧导出器"
	const retired = "停用旧导出器，修复会保持列顺序"
	input := func(id, content string, mode domain.WorkConstraintMode) domain.TaskWorkInput {
		t.Helper()
		added, err := f.s.AddWorkInput(f.ctx, f.scope, task.ID, domain.WorkInput{
			Content: content, Constraint: content, ConstraintMode: mode, DirectoryLimit: domain.WorkDirectoryUnchanged,
		}, key(id))
		if err != nil {
			t.Fatal(err)
		}
		return added
	}
	input("temporary", workaround, domain.AppendWorkConstraint)
	decision := input("retire temporary", retired, domain.ReplaceWorkConstraint)
	current := input("preserve old CSV", compatibility, domain.AppendWorkConstraint)
	oldMaterial := f.routedMessage(t, domain.MessageInput{Content: "旧版 CSV 的空导出也包含表头",
		RecipientMemberIDs: []domain.ID{"unavailable-member"}}, key("old csv example"), fixtureRouteSpec{}).Message
	archive.archive.Store(false)
	for i := 0; i < 200; i++ {
		f.message(t, domain.MessageInput{Content: fmt.Sprintf("不相关的日常消息 %d", i),
			RecipientMemberIDs: []domain.ID{owner.ID}}, key(fmt.Sprintf("noise:%d", i)))
	}
	linkedInput := domain.MessageInput{Content: "补充要求：检查引用的旧版样本", TaskID: task.ID, ReplyToMessageID: oldMaterial.ID}
	linked := f.routedMessage(t, linkedInput, key("link old csv example"), fixtureRouteSpec{}).Message
	if retry := f.message(t, linkedInput, key("link old csv example")).Message; retry.ID != linked.ID {
		t.Fatalf("replay created another task input message: %s and %s", retry.ID, linked.ID)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, owner.ID, key("leave before handover")); err != nil {
		t.Fatal(err)
	}
	decisions, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(decisions.Items) != 1 || decisions.Items[0].TaskID != task.ID ||
		decisions.Items[0].Kind != domain.HandoverDecision {
		t.Fatalf("handover decisions = %+v, %v", decisions, err)
	}
	handover := decisions.Items[0]
	if _, err := f.s.AnswerDecision(f.ctx, handover.ID, domain.AnswerInput{Version: handover.Version, MemberID: successor.ID}, key("handover")); err != nil {
		t.Fatal(err)
	}
	detail, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || detail.Mandate == nil || detail.Assignment == nil || detail.Assignment.MemberID != successor.ID ||
		!detail.CreatedAt.Before(present.AddDate(0, -3, 0)) {
		t.Fatalf("task handover = %+v, %v", detail, err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	r := nextRun(t, f.p)
	var packet struct {
		TaskID  domain.ID            `json:"task_id"`
		Facts   []domain.ContextFact `json:"facts"`
		History []domain.Message     `json:"history"`
		Pending []domain.Message     `json:"pending"`
	}
	if err := json.Unmarshal([]byte(r.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if r.NativeSessionID != "" || packet.TaskID != task.ID || !strings.Contains(r.Prompt, compatibility) ||
		!strings.Contains(r.Prompt, retired) || strings.Contains(r.Prompt, "不相关的日常消息") {
		t.Fatalf("handover received the wrong task context: %s", r.Prompt)
	}
	occurrences := 0
	for _, message := range append(packet.History, packet.Pending...) {
		if message.ID == oldMaterial.ID {
			occurrences++
		}
	}
	if occurrences != 1 {
		t.Fatalf("later linked CSV example appears %d times in the work input", occurrences)
	}
	for _, source := range []domain.TaskWorkInput{decision, current} {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: source.SourceMessageID})
		if err != nil || len(page.Items) != 1 || page.Items[0].Content != source.Content ||
			!page.Items[0].CreatedAt.Before(present.AddDate(0, -3, 0)) {
			t.Fatalf("constraint source %s disappeared: %+v, %v", source.SourceMessageID, page, err)
		}
	}
}

func TestChannelHistoryKeepsIssueReferencesAcrossUnrelatedMessages(t *testing.T) {
	f := newFixture(t)
	issue := f.message(t, domain.MessageInput{Content: "导出 BUG EXPORT-42。"}, key("issue")).Message
	f.message(t, domain.MessageInput{Content: "告警策略 ALERT-15。"}, key("other issue"))
	r, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{Text: "EXPORT-42"})
	if err != nil || len(r.Items) != 1 || r.Items[0].ID != issue.ID {
		t.Fatalf("search issue = %+v, %v", r, err)
	}
	follow := f.message(t, domain.MessageInput{Content: "继续核对旧版导出", ReplyToMessageID: issue.ID}, key("follow issue")).Message
	if follow.Scope != issue.Scope || follow.ReplyToMessageID != issue.ID || follow.QuoteExcerpt != issue.Content || follow.TaskID != "" {
		t.Fatalf("follow-up did not retain original message reference: %+v", follow)
	}
	foreign := sliceChannel(t, f, false)
	_, err = f.s.SendMessage(f.ctx, foreign.scope, domain.MessageInput{Content: "继续跟进", ReplyToMessageID: issue.ID}, key("cross-channel quote"))
	if !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.NotFound) {
		t.Fatalf("cross-channel reply was accepted: %v", err)
	}
}

func TestDelayedTriggerRemainsPendingBehindHistoryCursor(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "负责人", domain.Permanent)
	recipients := []domain.ID{owner.ID}
	release := make(chan struct{})
	var started atomic.Int32
	f.p.run = func(ctx context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if started.Add(1) == 1 {
			select {
			case <-release:
			case <-ctx.Done():
				return domain.ExecutionReceipt{}, ctx.Err()
			}
		}
		at := time.Now().UTC()
		err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"})
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: "native"}, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	first := f.message(t, domain.MessageInput{Content: "先到的触发", RecipientMemberIDs: recipients}, key("first pending")).Message
	firstRun := nextRun(t, f.p)
	second := f.message(t, domain.MessageInput{Content: "排队的触发", RecipientMemberIDs: recipients}, key("second pending")).Message
	if !strings.Contains(firstRun.Prompt, first.Content) || strings.Contains(firstRun.Prompt, second.Content) {
		t.Fatalf("first claim consumed a late trigger: %s", firstRun.Prompt)
	}
	close(release)
	r := nextRun(t, f.p)
	var packet struct {
		Pending []domain.Message `json:"pending"`
	}
	if err := json.Unmarshal([]byte(r.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if len(packet.Pending) != 1 || packet.Pending[0].ID != second.ID || !strings.Contains(r.Prompt, second.Content) {
		t.Fatalf("next claim lost the queued trigger: %+v prompt %s", packet, r.Prompt)
	}
}

func TestCompactionResumesBoundNativeSessionAfterEvidence(t *testing.T) {
	f := newFixture(t)
	one := f.member(t, "甲", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	first := f.message(t, domain.MessageInput{Content: "压缩前", RecipientMemberIDs: []domain.ID{one.ID}}, key("compact before"))
	nextRun(t, f.p)
	waitFor(t, func() bool {
		result, err := f.s.AgentRuns(f.ctx, f.scope, one.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return len(result.Items) == 1 && result.Items[0].State == domain.RunSucceeded
	})
	sessions, err := f.s.Sessions(f.ctx, first.Message.Scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("sessions %+v %v", sessions, err)
	}
	compacted, err := f.s.CompactSession(f.ctx, first.Message.Scope, sessions.Items[0].ID, key("compact"))
	if err != nil || compacted.CompactionState != domain.CompactionRequested {
		t.Fatalf("compaction %+v %v", compacted, err)
	}
	waitFor(t, func() bool {
		current, err := f.s.Sessions(f.ctx, first.Message.Scope, domain.PageQuery{})
		return err == nil && len(current.Items) == 1 && current.Items[0].CompactionState == domain.CompactionCompleted &&
			current.Items[0].CompactedThroughMessageID == "" && current.Items[0].CompactedThroughSequence == 0
	})
	f.message(t, domain.MessageInput{Content: "压缩后", RecipientMemberIDs: []domain.ID{one.ID}}, key("compact after"))
	r := nextRun(t, f.p)
	if r.NativeSessionID != "native" || !strings.Contains(r.Prompt, `"responsibility"`) || !strings.Contains(r.Prompt, "压缩后") {
		t.Fatalf("compacted native prompt %+v", r)
	}
}

func TestConstraintInputRequiresExplicitConfirmation(t *testing.T) {
	f := newFixture(t)
	worker := f.member(t, "负责人", domain.Permanent)
	request := f.routedMessage(t, domain.MessageInput{Content: "请完成结果计算"}, key("start natural"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "求出结果", SpeakerNames: []string{worker.Name}})
	task := approveFixtureTask(t, f, request, "authorize constraint task")
	updated, err := f.s.AddWorkInput(f.ctx, request.Message.Scope, task.ID,
		domain.WorkInput{Content: "补充约束", Constraint: "覆盖旧版格式", ConstraintMode: domain.ReplaceWorkConstraint}, key("new constraint"))
	if err != nil || updated.TaskRevision != 2 || updated.Status != "pending" {
		t.Fatalf("input %+v %v", updated, err)
	}
	providerAccepted, providerComplete := make(chan struct{}, 1), make(chan struct{})
	var blocked atomic.Bool
	f.p.run = func(ctx context.Context, r domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		at := time.Now().UTC()
		if err := events(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if blocked.CompareAndSwap(false, true) {
			providerAccepted <- struct{}{}
			select {
			case <-providerComplete:
			case <-ctx.Done():
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-providerAccepted:
	case <-time.After(4 * time.Second):
		t.Fatal("provider did not accept input")
	}
	read := func() domain.TaskWorkInput {
		p, err := f.s.WorkInputs(f.ctx, request.Message.Scope, task.ID, domain.PageQuery{})
		if err != nil || len(p.Items) != 1 {
			t.Fatalf("work inputs %+v %v", p, err)
		}
		return p.Items[0]
	}
	if state := read().Status; state != "pending" {
		t.Fatalf("provider acceptance marked %s", state)
	}
	run := nextRun(t, f.p)
	identity, err := f.s.AuthenticateMember(f.ctx, run.MCPToken)
	if err != nil || identity.TaskID != task.ID {
		t.Fatalf("task input did not reach its assigned execution: %+v, %v", identity, err)
	}
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm-input"}, WorkInputID: updated.ID}
	call := domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm-input").PayloadSHA256}
	if _, err := f.s.CallMemberTool(f.ctx, identity, call); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CallMemberTool(f.ctx, identity, call); err != nil {
		t.Fatalf("confirm replay failed: %v", err)
	}
	if current := read(); current.Status != "consumed" {
		t.Fatalf("confirmation was not committed: %+v", current)
	}
	close(providerComplete)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	detail, err := f.s.Task(f.ctx, request.Message.Scope, task.ID)
	if err != nil || detail.Revision != 2 || detail.AssigneeMemberID != worker.ID || detail.Assignment != nil ||
		detail.Status != domain.TaskCompleted || detail.CompletedAttemptID != identity.AttemptID || len(detail.Impacts) == 0 {
		t.Fatalf("constraints %+v %v", detail, err)
	}
}

func approveFixtureTask(t *testing.T, f fixture, msg domain.MessageResult, mutation string) domain.Task {
	t.Helper()
	if msg.Task != nil {
		return *msg.Task
	}
	if msg.Decision == nil {
		t.Fatalf("expected task or authorization decision: %+v", msg)
	}
	choice := 0
	if _, err := f.s.AnswerDecision(f.ctx, msg.Decision.ID, domain.AnswerInput{Version: msg.Decision.Version, OptionIndex: &choice}, key(mutation)); err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, msg.Message.Scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("expected exactly one authorized task in the fixture channel: %+v %v", tasks, err)
	}
	return tasks.Items[0]
}

func verifyNewBranchApplication(t *testing.T, f fixture, receipts *worktreeReceiptStore, project domain.Project, channel domain.Channel,
	task domain.Task, attempt domain.Attempt, repo string, approved domain.WorktreeReview, git func(...string) string, newText string,
) {
	t.Helper()
	base := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-qm", "source advances")
	sourceHead, sourceRef := git("rev-parse", "HEAD"), git("symbolic-ref", "HEAD")
	draft := filepath.Join(repo, "user draft.txt")
	if err := os.WriteFile(draft, []byte("keep local work"), 0600); err != nil {
		t.Fatal(err)
	}
	status := git("status", "--porcelain")
	observed, err := f.s.WorktreeReview(f.ctx, project.ID, attempt.ID, domain.WorktreeReviewQuery{})
	if err != nil || observed.Revision != approved.Revision || !observed.ApplyAllowed || observed.CurrentBlocked == "" || observed.SuggestedBranch == "" {
		t.Fatalf("new branch was not offered for an advanced source: %+v %v", observed, err)
	}
	input := domain.WorktreeApplyInput{Revision: approved.Revision, Mode: domain.WorktreeApplyNewBranch,
		NewBranch: "reviewed/fix-notes", Message: "编辑后的说明", Author: domain.WorktreeAuthor{Name: "提交作者", Email: "custom@example.invalid"}}
	target := "refs/heads/" + input.NewBranch
	if os.Getenv("AW_RUN_WORKTREE_E2E") == "1" {
		verifyWorktreeBrowser(t, f.s, project.Name, channel.Name, task.Title, input.NewBranch, "new_branch")
	} else {
		invalidAuthor := input
		invalidAuthor.Author.Name = `"提交作者"`
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, invalidAuthor, key("reject Git-normalized identity")); !errors.Is(err, domain.Invalid) {
			t.Fatalf("Git would change the requested author: %v", err)
		}
		git("branch", input.NewBranch)
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("occupied branch")); !errors.Is(err, domain.Conflict) || git("rev-parse", target) != sourceHead {
			t.Fatalf("existing branch was not preserved: %v", err)
		}
		git("branch", "-d", input.NewBranch)
		git("branch", "reviewed")
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("conflicting ref namespace")); !errors.Is(err, domain.Conflict) ||
			git("rev-parse", "refs/heads/reviewed") != sourceHead {
			t.Fatalf("a ref namespace collision must preserve the source ref and allow a fresh confirmation: %v", err)
		}
		git("branch", "-d", "reviewed")
		receipts.fail.Store(worktreeLostPreparedCommit)
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("publish new branch")); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated lost preparation: %v", err)
		}
		git("config", "--local", "user.name", "changed after confirmation")
		receipts.fail.Store(worktreeLostAppliedReceipt)
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("publish new branch")); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("simulated lost new branch receipt: %v", err)
		}
		newHead := git("rev-parse", target)
		git("update-ref", target, sourceHead, newHead)
		reconcile := domain.WorktreeApplyInput{Revision: input.Revision}
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, reconcile, key("reconcile after ref changed")); !errors.Is(err, domain.PreconditionRequired) ||
			git("rev-parse", target) != sourceHead {
			t.Fatalf("a prior write with a changed ref must stay unknown: %v", err)
		}
		pending, err := f.s.WorktreeReview(f.ctx, project.ID, attempt.ID, domain.WorktreeReviewQuery{})
		if err != nil || !pending.ReconcileNeeded {
			t.Fatalf("unknown branch write was not retained: %+v %v", pending, err)
		}
		git("update-ref", target, newHead, sourceHead)
		replayed, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, domain.WorktreeApplyInput{Revision: input.Revision}, key("reconcile new branch"))
		if err != nil || !replayed.Applied || replayed.Branch != input.NewBranch || git("rev-parse", target) != newHead {
			t.Fatalf("new branch was not idempotent: %+v %v", replayed, err)
		}
		input.NewBranch = "different-target"
		if _, err := f.s.ApplyWorktree(f.ctx, project.ID, attempt.ID, input, key("change confirmed branch")); !errors.Is(err, domain.Conflict) {
			t.Fatalf("changed target was not rejected: %v", err)
		}
		if _, err := f.s.ReleaseWorktree(f.ctx, project.ID, attempt.ID, key("release new branch worktree")); err != nil {
			t.Fatal(err)
		}
		changes, err := f.s.Changes(f.ctx, f.scope, domain.ChangesQuery{TaskID: task.ID})
		if err != nil || len(changes.Items) != 1 || changes.Items[0].Application != domain.WorktreeApplicationApplied ||
			changes.Items[0].WorktreeState != domain.WorktreeReleased || changes.Items[0].Branch != "reviewed/fix-notes" || len(changes.Items[0].Files) != 1 {
			t.Fatalf("工作树释放后合入记录错误 %+v %v", changes, err)
		}
		item := changes.Items[0]
		diff, err := f.s.ChangeFile(f.ctx, project.ID, item.RunID, item.Files[0].Key)
		if err != nil || !strings.Contains(diff.Patch, "+"+newText) {
			t.Fatalf("工作树释放后无法查看原补丁 %+v %v", diff, err)
		}
	}
	if git("rev-parse", "HEAD") != sourceHead || git("symbolic-ref", "HEAD") != sourceRef || git("status", "--porcelain") != status {
		t.Fatal("new branch changed the source ref, index or working tree")
	}
	if got, err := os.ReadFile(draft); err != nil || string(got) != "keep local work" {
		t.Fatalf("untracked file was not preserved: %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "note.txt")); err != nil || string(got) != "old" {
		t.Fatalf("source checkout was changed: %q %v", got, err)
	}
	if git("rev-parse", target+"^") != base || git("show", target+":note.txt") != newText || git("log", "--format=%B", "-1", target) != input.Message {
		t.Fatal("new branch did not contain the exact reviewed changes and edited message")
	}
	wantIdentity := "提交作者 <custom@example.invalid>/源仓库作者 <source@example.invalid>"
	if identity := git("log", "-1", "--format=%an <%ae>/%cn <%ce>", target); identity != wantIdentity {
		t.Fatalf("new branch identity = %q, want %q", identity, wantIdentity)
	}
}
