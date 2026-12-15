package platform_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestChannelTaskCSVHandoverAndWorkInput(t *testing.T) {
	root := t.TempDir()
	f := newCSVFixtureAt(t, root)
	owner := f.member(t, "A", domain.Permanent)
	buddy := f.member(t, "B", domain.Permanent)
	grant := func(member domain.Member) domain.WorkspaceGrant {
		t.Helper()
		g, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{Root: root, MemberID: member.ID, Scope: domain.ReadWrite}, csvKey("csv access "+member.Name))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	original, replacement := grant(owner), grant(buddy)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
		AllowWorkspaceChanges: true, AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: owner.ID}, csvKey("csv policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, csvKey("default A")); err != nil {
		t.Fatal(err)
	}

	type result struct {
		out domain.MessageResult
		err error
	}
	opened := make(chan result, 1)
	ownerRuns := make(chan taskRun, 2)
	var source domain.ID
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := "csv:" + string(req.SessionID)
		receipt := domain.ExecutionReceipt{Process: csvProcess, State: domain.RunSucceeded, NativeSessionID: native, AcceptedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &csvProcess}); err != nil {
			finished := time.Now().UTC()
			return domain.ExecutionReceipt{State: domain.RunNotStarted, FinishedAt: &finished}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return receipt, err
		}
		identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		if identity.TaskID != "" {
			run := taskRun{request: req, identity: identity, release: make(chan struct{})}
			select {
			case ownerRuns <- run:
			case <-ctx.Done():
				return receipt, ctx.Err()
			}
			select {
			case <-run.release:
			case <-ctx.Done():
				return receipt, ctx.Err()
			}
		} else if source != "" {
			if identity.MemberID == owner.ID && identity.TaskID == "" {
				input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose csv work"},
					SourceMessageID: source, Title: "修复旧版 CSV 导出列顺序", WorkspaceNeed: domain.WorkspaceWrite, GrantID: original.ID, RequirementQuote: "必须兼容旧版 CSV"}
				reply, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: csvKey("csv proposed input").PayloadSHA256})
				admitted := result{err: err}
				if err == nil {
					admitted.out = reply.(domain.MessageResult)
				}
				select {
				case opened <- admitted:
				default:
				}
			}
		}
		finished := time.Now().UTC()
		receipt.FinishedAt = &finished
		return receipt, nil
	}
	request := f.message(t, domain.MessageInput{Content: "请开始修改当前项目目录的 sample.csv 导出列顺序，必须兼容旧版 CSV"}, csvKey("csv original")).Message
	source = request.ID
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	var work domain.Task
	select {
	case admitted := <-opened:
		if admitted.err != nil || admitted.out.Task == nil || admitted.out.Decision != nil {
			t.Fatalf("CSV admission: %+v", admitted)
		}
		work = *admitted.out.Task
	case <-time.After(5 * time.Second):
		message, firstErr := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: request.ID})
		runs, secondErr := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{Limit: 2})
		status, _ := f.s.Providers(f.ctx)
		var route *domain.MessageRouteReceipt
		if len(message.Items) == 1 {
			route = message.Items[0].Route
		}
		t.Fatalf("CSV proposal was not admitted: route=%+v (%v), runs=%+v (%v), provider=%+v", route, firstErr, runs.Items, secondErr, status)
	}
	if work.AssigneeMemberID != owner.ID || !work.WorkspaceWrite || work.Requirement != "必须兼容旧版 CSV" {
		t.Fatalf("CSV task: %+v", work)
	}
	waitRun := func(member domain.ID) (taskRun, func()) {
		t.Helper()
		run := nextTaskRun(t, ownerRuns)
		release := sync.OnceFunc(func() { close(run.release) })
		t.Cleanup(release)
		if run.identity.MemberID != member || run.identity.TaskID != work.ID {
			t.Fatalf("unexpected CSV member or task: %s %s", run.identity.MemberID, run.identity.TaskID)
		}
		return run, release
	}
	memberCall := func(run taskRun, tool domain.ToolName, input any, key string) any {
		t.Helper()
		out, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: tool, Input: input, PayloadSHA256: csvKey(key).PayloadSHA256})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return out
	}
	consume := func(run taskRun, source domain.Message) {
		t.Helper()
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, work.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range inputs.Items {
			if input.SourceMessageID != source.ID {
				continue
			}
			if input.Status != "pending" || input.AssignmentID != run.identity.AssignmentID || input.WorkerMemberID != owner.ID || input.TaskRevision != 2 {
				t.Fatalf("unexpected CSV input: %+v", input)
			}
			key := "confirm-" + string(input.ID)
			in := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: key}, WorkInputID: input.ID}
			for range 2 {
				got := memberCall(run, domain.ToolConfirmWorkInput, in, key).(domain.TaskWorkInput)
				if got.ID != input.ID || got.Status != "consumed" {
					t.Fatalf("wrong input receipt: %+v", got)
				}
			}
			return
		}
		t.Fatalf("missing input for %q", source.Content)
	}
	_, releaseOriginal := waitRun(owner.ID)
	progress := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "修到哪了？"}, csvKey("csv progress")).Message
	waitForCSV(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == progress.ID {
				if run.TaskID != "" {
					t.Fatalf("progress question entered work lane: %+v", run.Turn)
				}
				return true
			}
		}
		return false
	})
	supplement := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "必须保留表头", ReplyToMessageID: request.ID}, csvKey("csv supplement")).Message
	waitForCSV(t, func() bool {
		items, err := f.s.WorkInputs(f.ctx, f.scope, work.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		return len(items.Items) == 1 && items.Items[0].SourceMessageID == supplement.ID
	})
	releaseOriginal()
	revised, releaseRevised := waitRun(owner.ID)
	consume(revised, supplement)
	notice := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "A 继续修，@B 知会", RecipientMemberIDs: []domain.ID{buddy.ID}},
		csvKey("csv notify B")).Message
	waitForCSV(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, buddy.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == notice.ID && run.TaskID == "" {
				return true
			}
		}
		return false
	})
	waitForCSV(t, func() bool {
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, work.ID, domain.PageQuery{})
		return err == nil && len(inputs.Items) == 2
	})
	releaseRevised()
	continued, releaseContinued := waitRun(owner.ID)
	consume(continued, notice)
	before, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || before.Assignment == nil || before.Mandate == nil || before.Assignment.MemberID != owner.ID || before.Revision != 2 ||
		len(before.Mandate.GrantIDs) != 1 || before.Mandate.GrantIDs[0] != original.ID {
		t.Fatalf("continued original assignment: %+v %v", before, err)
	}
	reassign := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "@B，你接手修", RecipientMemberIDs: []domain.ID{buddy.ID}},
		csvKey("csv takeover")).Message
	var decision domain.Decision
	waitForCSV(t, func() bool {
		page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range page.Items {
			if d.SourceMessageID == reassign.ID && d.TaskID == work.ID && d.Kind == domain.HandoverDecision {
				decision = d
				return true
			}
		}
		return false
	})
	releaseContinued()
	waitForCSV(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, continued.identity.TurnID)
		return err == nil && run.Trigger != nil && run.Trigger.ID == notice.ID && run.State == domain.RunSucceeded
	})
	if current, _ := f.s.Task(f.ctx, f.scope, work.ID); current.AssigneeMemberID != owner.ID || current.Assignment == nil || current.Status == domain.TaskCompleted {
		t.Fatalf("assignment moved before confirmation: %+v", current)
	}
	first := 0
	ans := domain.AnswerInput{Version: decision.Version, OptionIndex: &first}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, csvKey("csv accept handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover confirmation: %+v %v", receipt, err)
	}
	after, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || after.Assignment == nil || after.Mandate == nil || after.Assignment.MemberID != buddy.ID ||
		len(after.Mandate.GrantIDs) != 1 || after.Mandate.GrantIDs[0] != replacement.ID || after.Mandate.AuthorityGeneration != before.Mandate.AuthorityGeneration+1 {
		t.Fatalf("new assignment: %+v %v", after, err)
	}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, csvKey("csv retry handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover replay: %+v %v", receipt, err)
	}
	afterReplay, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || afterReplay.Assignment == nil || afterReplay.Assignment.ID != after.Assignment.ID {
		t.Fatalf("replay changed the assignment: %v", err)
	}

	run, finish := waitRun(buddy.ID)
	if run.identity.AssignmentID != after.Assignment.ID || !strings.Contains(run.request.Prompt, supplement.Content) {
		t.Fatal("replacement did not receive the updated CSV requirements")
	}
	const csv = "name,amount\nexample,1\n"
	write := domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-csv"}, Path: "sample.csv", Content: csv, WriteGrantID: replacement.ID}
	firstWrite := memberCall(run, domain.ToolWriteWorkspaceFile, write, write.IdempotencyKey).(domain.ToolWriteWorkspaceFileResult)
	replay := memberCall(run, domain.ToolWriteWorkspaceFile, write, write.IdempotencyKey).(domain.ToolWriteWorkspaceFileResult)
	if firstWrite.OperationID == "" || firstWrite != replay {
		t.Fatal("CSV write replay did not return the original receipt")
	}
	finish()
	waitForCSV(t, func() bool {
		detail, err := f.s.Task(f.ctx, f.scope, work.ID)
		return err == nil && detail.Status == domain.TaskCompleted && detail.CompletedAttemptID == run.identity.AttemptID && detail.Assignment == nil
	})
	data, err := os.ReadFile(filepath.Join(root, "sample.csv"))
	if err != nil || string(data) != csv {
		t.Fatalf("CSV data %q: %v", data, err)
	}
	saved, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
	if err != nil || saved.MemberID != buddy.ID || saved.State != domain.RunSucceeded || len(saved.Operations) != 1 || saved.Operations[0].ID != firstWrite.OperationID {
		t.Fatalf("unexpected CSV write evidence: %v", err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, work.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 2 || inputs.Items[0].Status != "consumed" || inputs.Items[1].Status != "consumed" {
		t.Fatalf("unconsumed or repeated inputs: %+v %v", inputs.Items, err)
	}
	pending, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("completed CSV left pending decisions: %d %v", len(pending.Items), err)
	}
}

var csvProcess = domain.ProcessIdentity{PID: 522, PGID: 522, StartedAt: "fixture-started", BootID: "fixture-boot"}

type csvProvider struct {
	run func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error)
}

func (*csvProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	return []domain.ProviderStatus{{ID: "csv-fixture", Path: "/csv-fixture", Version: "1", Install: domain.InstallPresent,
		Account: domain.AccountLoggedIn, MCPToolRoute: true}}, nil
}

func (p *csvProvider) Run(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return p.run(ctx, req, events)
}

func (*csvProvider) Inspect(context.Context, domain.ProcessIdentity) (domain.ProcessState, error) {
	return domain.ProcessMatching, nil
}

func (*csvProvider) Compact(context.Context, domain.RunRequest) (domain.CompactionReceipt, error) {
	return domain.CompactionReceipt{}, domain.Unavailable
}

func (*csvProvider) Cancel(context.Context, domain.ProcessIdentity, string) error { return nil }

type csvFixture struct {
	ctx   context.Context
	s     *platform.Service
	p     *csvProvider
	scope domain.Scope
}

func newCSVFixture(t *testing.T) csvFixture {
	t.Helper()
	return newCSVFixtureAt(t, "")
}

func newCSVFixtureAt(t *testing.T, projectRoot string) csvFixture {
	t.Helper()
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
	p := &csvProvider{}
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "app"), MaxActive: 3, MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "CSV", RootPath: projectRoot, CreateDefaultChannel: true}, csvKey("CSV project"))
	if err != nil {
		t.Fatal(err)
	}
	return csvFixture{ctx: ctx, s: s, p: p, scope: domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}}
}

func csvKey(text string) domain.Mutation {
	return domain.Mutation{Key: text, PayloadSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
}

func (f csvFixture) member(t *testing.T, name string, lifecycle domain.MemberLifecycle) domain.Member {
	t.Helper()
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: name, Role: "协作", ProviderID: "csv-fixture", Lifecycle: lifecycle}, csvKey(name))
	if err != nil {
		t.Fatal(err)
	}
	return member
}

func (f csvFixture) message(t *testing.T, in domain.MessageInput, key domain.Mutation) domain.MessageResult {
	t.Helper()
	result, err := f.s.SendMessage(f.ctx, f.scope, in, key)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func waitForCSV(t *testing.T, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if f() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("CSV 场景等待超时")
}

func TestChannelTaskExplicitDirectoryAuthorizationRequiresCurrentUserWords(t *testing.T) {
	const requirement = "保持旧列兼容"
	for _, tc := range []struct {
		name      string
		body      string
		withGrant bool
		admits    bool
	}{
		{name: "授权仅本次写入", body: "允许本次写入当前项目目录，修复 CSV。验收：" + requirement, withGrant: true, admits: true},
		{name: "未指定补充要求", body: "允许本次写入当前项目目录，修复 CSV。", withGrant: true, admits: true},
		{name: "询问能否授权", body: "允许本次写入当前项目目录吗？", withGrant: true},
		{name: "引用旧授权", body: "引用历史记录「允许本次写入当前项目目录」。验收：" + requirement, withGrant: true},
		{name: "当前成员无匹配授权", body: "允许本次写入当前项目目录，修复 CSV。验收：" + requirement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			f := newCSVFixtureAt(t, root)
			owner := f.member(t, "A", domain.Permanent)
			if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, csvKey("explicit default")); err != nil {
				t.Fatal(err)
			}
			var grant domain.WorkspaceGrant
			if tc.withGrant {
				var err error
				grant, err = f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{Root: root, MemberID: owner.ID, Scope: domain.ReadWrite}, csvKey("explicit grant"))
				if err != nil {
					t.Fatal(err)
				}
			}
			message := f.message(t, domain.MessageInput{Content: tc.body}, csvKey("explicit request")).Message
			type result struct {
				out domain.MessageResult
				err error
			}
			outcomes := make(chan result, 1)
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &csvProcess}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				native := "authorization:" + string(req.SessionID)
				if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					outcomes <- result{err: err}
					return domain.ExecutionReceipt{}, err
				}
				if id.TaskID == "" {
					in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "suggest explicit work"}, SourceMessageID: message.ID,
						Title: "修复 CSV", WorkspaceNeed: domain.WorkspaceWrite, GrantID: grant.ID}
					if strings.Contains(tc.body, requirement) {
						in.RequirementQuote = requirement
					}
					reply, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolCreateTask, Input: in, PayloadSHA256: csvKey("directory proposal").PayloadSHA256})
					item := result{err: err}
					if err == nil {
						item.out = reply.(domain.MessageResult)
					}
					outcomes <- item
				}
				return domain.ExecutionReceipt{Process: csvProcess, State: domain.RunSucceeded, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &at}, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			var observed result
			select {
			case observed = <-outcomes:
			case <-time.After(5 * time.Second):
				t.Fatal("任务提议未完成")
			}
			if observed.err != nil {
				t.Fatal(observed.err)
			}
			if !tc.admits {
				if observed.out.Task != nil || observed.out.Decision == nil || observed.out.Decision.Kind != domain.AuthorizationDecision {
					t.Fatalf("权限不足须待决：%+v", observed.out)
				}
				return
			}
			if observed.out.Task == nil || observed.out.Decision != nil {
				t.Fatalf("有效原话直接准入：%+v", observed.out)
			}
			task, err := f.s.Task(f.ctx, f.scope, observed.out.Task.ID)
			if err != nil || task.Mandate == nil || task.Mandate.AuthorityKind != domain.ExplicitAuthority ||
				task.Mandate.OriginMessageID != message.ID || len(task.Mandate.GrantIDs) != 1 || task.Mandate.GrantIDs[0] != grant.ID {
				t.Fatalf("准入与本次授权绑定：%+v %v", task, err)
			}
		})
	}
}

func TestChannelTaskDelegationResumesWhenChildExitsWithoutHandback(t *testing.T) {
	f := newCSVFixture(t)
	owner := f.member(t, "负责成员", domain.Permanent)
	child := f.member(t, "检查成员", domain.Permanent)
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, csvKey("batch default")); err != nil {
		t.Fatal(err)
	}
	policy := domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
		AllowAutoText: true, DiscussionBudget: 3, CoordinatorMemberID: owner.ID}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, policy, csvKey("batch policy")); err != nil {
		t.Fatal(err)
	}
	request := f.message(t, domain.MessageInput{Content: "请开始检查 CSV，验收保留表头"}, csvKey("batch request")).Message
	var firstOwnerTurn atomic.Bool
	created := make(chan domain.ID, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := "batch:" + string(req.SessionID)
		if err := emit(domain.ProviderEvent{Process: &csvProcess}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if id.MemberID == owner.ID {
			switch {
			case id.TaskID == "":
				in := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "batch create task"},
					SourceMessageID: request.ID, Title: "检查 CSV", RequirementQuote: "保留表头"}
				reply, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolCreateTask, Input: in, PayloadSHA256: csvKey("batch create payload").PayloadSHA256})
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if result := reply.(domain.MessageResult); result.Task != nil {
					created <- result.Task.ID
				}
			case firstOwnerTurn.CompareAndSwap(false, true):
				in := domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "batch delegate once"}, TaskID: id.TaskID,
					DelegationInput: domain.DelegationInput{DelegateMemberID: child.ID, Question: "检查旧版 CSV 是否保留表头"}}
				_, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolDelegateWork, Input: in, PayloadSHA256: csvKey("batch delegate payload").PayloadSHA256})
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
			}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: csvProcess, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var taskID domain.ID
	select {
	case taskID = <-created:
	case <-time.After(5 * time.Second):
		t.Fatal("委派场景未建任务")
	}
	waitForCSV(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		wakeups := 0
		for _, run := range runs.Items {
			if run.TaskID == taskID && run.Trigger != nil && strings.Contains(run.Trigger.Content, "缺少正式交回") {
				wakeups++
			}
		}
		if wakeups > 1 {
			t.Fatalf("同批未交回重复唤醒 %d 次", wakeups)
		}
		return wakeups == 1
	})
	childRuns, err := f.s.AgentRuns(f.ctx, f.scope, child.ID, domain.PageQuery{Limit: 20})
	if err != nil || len(childRuns.Items) != 1 || childRuns.Items[0].State != domain.RunSucceeded {
		t.Fatalf("子轮原生成功回执应保留：%+v %v", childRuns.Items, err)
	}
	reports, err := f.s.WorkReports(f.ctx, f.scope, taskID, domain.PageQuery{})
	if err != nil || len(reports.Items) != 0 {
		t.Fatalf("CLI 成功不算正式交回：%+v %v", reports.Items, err)
	}
}

func TestChannelTaskExperienceToolsKeepWorkEvidenceScoped(t *testing.T) {
	f := newCSVFixture(t)
	owner, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "经验核对成员", ProviderID: "csv-fixture", Lifecycle: domain.Permanent,
		Tools: []domain.ToolName{domain.ToolCreateTask, domain.ToolSearchExperiences, domain.ToolRecordExperience}}, csvKey("experience member"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, csvKey("experience default")); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
		AllowAutoText: true, CoordinatorMemberID: owner.ID}, csvKey("experience policy")); err != nil {
		t.Fatal(err)
	}
	other := f.message(t, domain.MessageInput{Content: "另外的 CSV 问题采用旧方案"}, csvKey("other csv source")).Message
	request := f.message(t, domain.MessageInput{Content: "请开始核对 CSV，验收保留表头"}, csvKey("experience task source")).Message
	saveExperience := func(msg domain.Message, task domain.ID) (domain.ProjectExperience, error) {
		return f.s.SaveExperience(f.ctx, f.scope.ProjectID, domain.ExperienceInput{ChannelID: f.scope.ChannelID, TaskID: task,
			OriginalMessageID: msg.ID, Problem: "CSV 验收", Decision: msg.Content, Component: "csv", ApplicableVersion: "v2"}, csvKey("record experience "+string(msg.ID)))
	}
	otherItem, err := saveExperience(other, "")
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan domain.ID, 1)
	complete := make(chan error, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := "experience:" + string(req.SessionID)
		receipt := domain.ExecutionReceipt{Process: csvProcess, State: domain.RunSucceeded, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &csvProcess}); err != nil {
			return receipt, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: native}); err != nil {
			return receipt, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		call := func(tool domain.ToolName, arg any) (any, error) {
			return f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: tool, Input: arg, PayloadSHA256: csvKey("experience " + string(tool)).PayloadSHA256})
		}

		if id.TaskID == "" {
			if !strings.Contains(req.Prompt, request.Content) {
				return receipt, nil
			}
			matches, err := call(domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{Query: "csv"})
			if err != nil || len(matches.(domain.Page[domain.ProjectExperience]).Items) != 1 ||
				matches.(domain.Page[domain.ProjectExperience]).Items[0].ID != otherItem.ID {
				err = fmt.Errorf("聊天泳道搜索经验：%v %v", matches, err)
				complete <- err
				return receipt, err
			}
			proposed, err := call(domain.ToolCreateTask, domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "experience proposal"},
				SourceMessageID: request.ID, Title: "核对 CSV", RequirementQuote: "保留表头"})
			if err != nil || proposed.(domain.MessageResult).Task == nil {
				err = fmt.Errorf("经验测试任务准入：%v %v", proposed, err)
				complete <- err
				return receipt, err
			}
			item, err := saveExperience(request, proposed.(domain.MessageResult).Task.ID)
			if err != nil {
				complete <- err
				return receipt, err
			}
			ready <- item.ID
			return receipt, nil
		}
		var want domain.ID
		select {
		case want = <-ready:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
		matches, err := call(domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{Query: "csv"})
		if err != nil || len(matches.(domain.Page[domain.ProjectExperience]).Items) != 1 ||
			matches.(domain.Page[domain.ProjectExperience]).Items[0].ID != want {
			err = fmt.Errorf("工作泳道搜索经验：%v %v", matches, err)
			complete <- err
			return receipt, err
		}
		_, err = call(domain.ToolRecordExperience, domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "unrelated source"},
			TaskID: id.TaskID, OriginalMessageID: other.ID, Problem: "CSV 验收", Decision: "引用其他工作", Component: "csv", ApplicableVersion: "v2"})
		if !errors.Is(err, domain.NotFound) {
			err = fmt.Errorf("工作泳道接受未关联来源：%v", err)
			complete <- err
			return receipt, err
		}
		complete <- nil
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-complete:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("体验范围检查未完成")
	}
}
