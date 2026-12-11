package platform_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestIndependentVerifierUsesCurrentTaskSources(t *testing.T) {
	const constraint = "必须标注特殊样本编号"
	const goal = "列出甲区档案标签"
	const acceptance = "逐项核对乙区清册"
	for _, tc := range []struct {
		name     string
		explicit bool
		approval bool
		move     string
	}{
		{name: "direct intact"},
		{name: "direct with scope check", move: constraint},
		{name: "explicit intact", explicit: true},
		{name: "explicit goal with scope check", explicit: true, move: goal},
		{name: "approved acceptance with scope check", explicit: true, approval: true, move: acceptance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, owner, verifier, a, b := verifierSourceFixture(t, !tc.approval)
			publish := func(text string) domain.Message {
				return storedVerificationSource(t, f, domain.MessageInput{Content: text}, key(text))
			}
			sources := map[string]domain.Message{constraint: publish(constraint)}
			kept := publish("补充约束：保留样本来源")
			request := "请整理样本报告"
			spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "整理样本报告", SpeakerNames: []string{owner.Name}}
			if tc.explicit {
				sources[goal] = publish("目标：" + goal)
				sources[acceptance] = publish("验收：" + acceptance)
				request = "按刚才讨论的开始做"
				spec = fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal, SpeakerNames: []string{owner.Name}, ObjectiveText: sources[goal].Content,
					AcceptanceText: sources[acceptance].Content, AcceptanceQuote: acceptance}
			}
			admitted := f.routedMessage(t, domain.MessageInput{Content: request}, key("admit report"), spec)
			task := admitted.Task
			if admitted.Decision != nil {
				if task != nil {
					t.Fatalf("expected a decision before admission: %+v", admitted)
				}
				approve := 0
				if _, err := f.s.AnswerDecision(f.ctx, admitted.Decision.ID, domain.AnswerInput{Version: admitted.Decision.Version, OptionIndex: &approve}, key("approve report")); err != nil {
					t.Fatal(err)
				}
				page, err := f.s.Tasks(f.ctx, a, domain.PageQuery{})
				if err != nil || len(page.Items) != 1 {
					t.Fatalf("approval did not admit the report: %+v, %v", page, err)
				}
				task = &page.Items[0]
			}
			if task == nil || tc.explicit && task.Acceptance != acceptance {
				t.Fatalf("admission did not retain its historical discussion inputs: %+v", task)
			}
			seedVerifierTaskFact(t, f, *task, sources[constraint])
			seedVerifierTaskFact(t, f, *task, kept)
			moved := sources[tc.move]
			if moved.ID != "" {
				checkVerifierSourceOutsideChannel(t, f, moved, b)
			}
			reopenFixture(t, &f)
			historical, err := f.s.Task(f.ctx, a, task.ID)
			if err != nil || historical.Mandate == nil || historical.Title != task.Title || historical.Description != task.Description ||
				historical.Acceptance != task.Acceptance || historical.Mandate.Description != task.Description || historical.Mandate.Acceptance != task.Acceptance {
				t.Fatalf("task or mandate history changed after restart: %+v, %v", historical, err)
			}
			var facts []domain.ContextFact
			err = f.db.View(f.ctx, func(r domain.Reader) error {
				facts, err = r.ContextFacts(a, task.ID)
				return err
			})
			if err != nil || !slices.ContainsFunc(facts, func(fact domain.ContextFact) bool { return fact.SourceMessageID == kept.ID }) {
				t.Fatalf("unexpected confirmed sources in the original channel: %+v, %v", facts, err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			ordinary := nextRun(t, f.p)
			if !strings.Contains(ordinary.Prompt, request) {
				t.Fatalf("task prompt omitted original request: %s", ordinary.Prompt)
			}
			prompt := captureSourceVerification(t, f, a, *task, owner, verifier)
			for _, want := range []string{request, kept.Content, string(kept.ID)} {
				if !strings.Contains(prompt, want) {
					t.Errorf("verifier prompt omitted the in-scope input %q: %s", want, prompt)
				}
			}
			for text, source := range sources {
				if !strings.Contains(prompt, text) || !strings.Contains(prompt, string(source.ID)) {
					t.Errorf("verifier prompt omitted the in-scope input %q: %s", text, prompt)
				}
			}
		})
	}
}

func TestIndependentVerifierUsesPreparationTaskSources(t *testing.T) {
	f, owner, verifier, a, b := verifierSourceFixture(t, true)
	kept := storedVerificationSource(t, f, domain.MessageInput{Content: "必须列出记录来源"}, key("kept constraint"))
	moved := storedVerificationSource(t, f, domain.MessageInput{Content: "补充约束：标记待归档的编号"}, key("baseline constraint"))
	parent := f.routedMessage(t, domain.MessageInput{Content: "请整理样本报告"}, key("parent report"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "整理样本报告", SpeakerNames: []string{owner.Name}})
	if parent.Task == nil {
		t.Fatalf("parent did not capture the original discussion: %+v", parent.Task)
	}
	const description = "准备一份待核对的条目表"
	const acceptance = "每项都能复查"
	input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split report"}, Title: "准备样本条目", Description: description, Acceptance: acceptance}
	type splitResult struct {
		task domain.Task
		err  error
	}
	split := make(chan splitResult, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		if strings.HasSuffix(req.MCPURL, verifierMCP) {
			return receipt, nil
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil || id.TaskID != parent.Task.ID {
			return receipt, err
		}
		out, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: key(input.IdempotencyKey).PayloadSHA256})
		child, _ := out.(domain.Task)
		split <- splitResult{child, err}
		return receipt, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var child domain.Task
	select {
	case result := <-split:
		if result.err != nil || result.task.ID == "" || result.task.Description != description {
			t.Fatalf("preparation task did not record its own description: %+v, %v", result.task, result.err)
		}
		child = result.task
	case <-time.After(4 * time.Second):
		t.Fatal("parent did not create the preparation task through member tools")
	}
	checkVerifierSourceOutsideChannel(t, f, moved, b)
	seedVerifierTaskFact(t, f, child, kept)
	nextRun(t, f.p)
	nextRun(t, f.p)
	prompt := captureSourceVerification(t, f, a, child, owner, verifier)
	if strings.Contains(prompt, moved.Content) || strings.Contains(prompt, string(moved.ID)) {
		t.Fatalf("verification read an unlinked source: %s", prompt)
	}
	for _, want := range []string{input.Title, description, acceptance, kept.Content, string(kept.ID)} {
		if !strings.Contains(prompt, want) {
			t.Errorf("preparation verifier omitted %q: %s", want, prompt)
		}
	}

}

func TestIndependentVerifierUsesRepairTaskSources(t *testing.T) {
	f, owner, verifier, a, b := verifierSourceFixture(t, true)
	publish := func(text string) domain.Message {
		return storedVerificationSource(t, f, domain.MessageInput{Content: text}, key(text))
	}
	const goal = "列出东区专有样本"
	const acceptance = "核对清单中的批次与序号"
	const reason = "补齐缺失的批次"
	moved := publish("目标：" + goal)
	criterion := publish("验收：" + acceptance)
	kept := publish("必须保留样本登记时间")
	parent := f.routedMessage(t, domain.MessageInput{Content: "按刚才讨论的开始做"}, key("parent report"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal, SpeakerNames: []string{owner.Name}, ObjectiveText: moved.Content, AcceptanceText: criterion.Content, AcceptanceQuote: acceptance})
	if parent.Task == nil || parent.Task.Acceptance != acceptance {
		t.Fatalf("missing the original task acceptance: %+v", parent.Task)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	sub := submitCompletedSourceTask(t, f, a, *parent.Task, owner)
	review, err := f.s.Review(f.ctx, a, parent.Task.ID, domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewRejected,
		Reason: reason, Repair: true}, key("repair report"))
	if err != nil {
		t.Fatal(err)
	}
	repair, err := f.s.Task(f.ctx, a, review.RepairTaskID)
	if err != nil || !strings.Contains(repair.Description, goal) || repair.Acceptance != acceptance {
		t.Fatalf("repair task lost its history: %+v, %v", repair, err)
	}
	checkVerifierSourceOutsideChannel(t, f, moved, b)
	seedVerifierTaskFact(t, f, repair.Task, kept)
	nextRun(t, f.p)
	prompt := captureSourceVerification(t, f, a, repair.Task, owner, verifier)
	for _, want := range []string{reason, acceptance, string(criterion.ID), kept.Content, string(kept.ID)} {
		if !strings.Contains(prompt, want) {
			t.Errorf("repair verifier omitted %q: %s", want, prompt)
		}
	}

}

func verifierSourceFixture(t *testing.T, auto bool) (fixture, domain.Member, domain.Member, domain.Scope, domain.Scope) {
	t.Helper()
	f := newFixture(t)
	owner := f.member(t, "样本报告负责人", domain.Permanent)
	verifier := f.member(t, "独立验证者", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: auto,
		AllowPreparation: true}, key("verifier source policy")); err != nil {
		t.Fatal(err)
	}
	return f, owner, verifier, f.scope, f.fixtureChannel(t, "其他样本", "other channel")
}

func captureSourceVerification(t *testing.T, f fixture, scope domain.Scope, task domain.Task, owner, verifier domain.Member) string {
	t.Helper()
	sub := submitCompletedSourceTask(t, f, scope, task, owner)
	if _, err := f.s.RequestVerification(f.ctx, scope, task.ID, domain.VerificationRequestInput{SubmissionID: sub.ID, VerifierMemberID: verifier.ID}, key("verify report")); err != nil {
		t.Fatal(err)
	}
	req := nextRun(t, f.p)
	_, body, _ := strings.Cut(req.Prompt, "\n")
	var packet struct {
		TaskID       domain.ID `json:"task_id"`
		SubmissionID domain.ID `json:"submission_id"`
		TaskRevision int64     `json:"task_revision"`
	}
	if err := json.Unmarshal([]byte(body), &packet); err != nil || !req.SingleUse || !strings.HasSuffix(req.MCPURL, verifierMCP) ||
		packet.TaskID != task.ID || packet.SubmissionID != sub.ID || packet.TaskRevision != sub.TaskRevision {
		t.Fatalf("provider request did not bind the verifier to the submitted task version: %+v, %v", packet, err)
	}
	return req.Prompt
}

func submitCompletedSourceTask(t *testing.T, f fixture, scope domain.Scope, task domain.Task, owner domain.Member) domain.Submission {
	t.Helper()
	var attempt domain.ID
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, scope, owner.ID, domain.PageQuery{})
		if err != nil {
			return false
		}
		for _, run := range page.Items {
			if run.State == domain.RunSucceeded && run.Attempt != nil && run.Attempt.TaskID == task.ID {
				attempt = run.Attempt.ID
				return true
			}
		}
		return false
	})
	sub, err := f.s.Submit(f.ctx, scope, task.ID, domain.SubmissionInput{AttemptID: attempt, Summary: "样本清单已整理"}, key("submit report"))
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func seedVerifierTaskFact(t *testing.T, f fixture, task domain.Task, source domain.Message) {
	t.Helper()
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if _, err := tx.LinkTaskMessage(domain.TaskMessageLink{Scope: scope, TaskID: task.ID, MessageID: source.ID, LinkedBy: domain.LocalUser,
			Reason: "confirmed_constraint", CreatedAt: source.CreatedAt}); err != nil {
			return err
		}
		head, err := tx.TaskFactHead(scope, task.ID)
		if err != nil {
			return err
		}
		return tx.InsertContextFact(domain.ContextFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: head.Revision + 1,
			Slot: 4, Kind: domain.FactConstraint, Content: source.Content, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: source.CreatedAt})
	}); err != nil {
		t.Fatal(err)
	}
}

func checkVerifierSourceOutsideChannel(t *testing.T, f fixture, m domain.Message, other domain.Scope) {
	t.Helper()
	page, err := f.s.History(f.ctx, other, domain.HistoryQuery{MessageID: m.ID})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("message from the source channel surfaced elsewhere: %+v, %v", page, err)
	}
}

func storedVerificationSource(t *testing.T, f fixture, in domain.MessageInput, mutation domain.Mutation) domain.Message {
	t.Helper()
	in.RecipientMemberIDs = []domain.ID{"unavailable-fixture-recipient"}
	return f.message(t, in, mutation).Message
}
