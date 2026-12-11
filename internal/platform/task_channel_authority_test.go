package platform_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestChannelTaskCSVHandoverAndWorkInput(t *testing.T) {
	f := newCSVFixture(t)
	owner := f.member(t, "A", domain.Permanent)
	buddy := f.member(t, "B", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: owner.ID}, csvKey("csv policy")); err != nil {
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
	var source domain.ID
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &csvProcess}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "csv:" + string(req.SessionID)}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if source != "" {
			identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				select {
				case opened <- result{err: err}:
				default:
				}
				return domain.ExecutionReceipt{}, err
			}
			if identity.MemberID == owner.ID && identity.TaskID == "" {
				input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose csv work"},
					SourceMessageID: source, Title: "修复旧版 CSV 导出列顺序", AcceptanceQuote: "必须兼容旧版 CSV"}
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
		return domain.ExecutionReceipt{Process: csvProcess, State: domain.RunSucceeded, NativeSessionID: "csv:" + string(req.SessionID), AcceptedAt: &at, FinishedAt: &at}, nil
	}
	request := f.message(t, domain.MessageInput{Content: "请开始修复导出列顺序，必须兼容旧版 CSV"}, csvKey("csv original")).Message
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
	if work.AssigneeMemberID != owner.ID || work.Acceptance != "必须兼容旧版 CSV" {
		t.Fatalf("CSV task: %+v", work)
	}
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
	before, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || before.Assignment == nil || before.Mandate == nil || before.Assignment.MemberID != owner.ID || before.Revision != 2 {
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
	if current, _ := f.s.Task(f.ctx, f.scope, work.ID); current.AssigneeMemberID != owner.ID {
		t.Fatalf("assignment moved before confirmation: %+v", current)
	}
	first := 0
	ans := domain.AnswerInput{Version: decision.Version, OptionIndex: &first}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, csvKey("csv accept handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover confirmation: %+v %v", receipt, err)
	}
	after, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || after.Assignment == nil || after.Mandate == nil || after.Assignment.MemberID != buddy.ID ||
		after.Mandate.AuthorityGeneration != before.Mandate.AuthorityGeneration+1 {
		t.Fatalf("new assignment: %+v %v", after, err)
	}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, csvKey("csv retry handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover replay: %+v %v", receipt, err)
	}
	afterReplay, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || afterReplay.Assignment == nil || afterReplay.Assignment.ID != after.Assignment.ID {
		t.Fatalf("replay changed the assignment: %v", err)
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
	project, err := s.CreateProject(ctx, domain.ProjectInput{Name: "CSV", CreateDefaultChannel: true}, csvKey("CSV project"))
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
