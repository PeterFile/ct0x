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
		{name: "direct corrected", move: constraint},
		{name: "explicit intact", explicit: true},
		{name: "explicit corrected goal", explicit: true, move: goal},
		{name: "approved corrected acceptance", explicit: true, approval: true, move: acceptance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, owner, verifier, a, b := verifierSourceFixture(t, !tc.approval)
			publish := func(text string) domain.Message {
				return f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: text, Routing: domain.RoutePublic}, key(text)).Message
			}
			sources := map[string]domain.Message{constraint: publish(constraint)}
			kept := publish("补充约束：保留样本来源")
			f.seedThreadFact(t, sources[constraint], domain.ThreadConstraint, 4)
			f.seedThreadFact(t, kept, domain.ThreadConstraint, 4)
			request := "请整理样本报告"
			spec := fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "整理样本报告"}
			if tc.explicit {
				sources[goal] = publish("目标：" + goal)
				sources[acceptance] = publish("验收：" + acceptance)
				request = "按刚才讨论的开始做"
				spec = fixtureRouteSpec{Intent: routeproposal.BeginWork, Goal: goal, ObjectiveText: sources[goal].Content,
					AcceptanceText: sources[acceptance].Content, AcceptanceQuote: acceptance}
			}
			admitted := f.routedMessage(t, domain.MessageInput{ThreadID: a.ThreadID, Content: request, RecipientMemberIDs: []domain.ID{owner.ID}}, key("admit report"), spec)
			task := admitted.Task
			if tc.approval {
				if admitted.Decision == nil || task != nil {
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
			if task == nil || !strings.Contains(task.Description, constraint) || tc.explicit && task.Acceptance != acceptance {
				t.Fatalf("admission did not retain its historical discussion inputs: %+v", task)
			}
			moved := sources[tc.move]
			if moved.ID != "" {
				correctFactSource(t, f, moved, b)
			}
			reopenFixture(t, &f)
			historical, err := f.s.Task(f.ctx, a, task.ID)
			if err != nil || historical.Mandate == nil || historical.Title != task.Title || historical.Description != task.Description ||
				historical.Acceptance != task.Acceptance || historical.Mandate.Description != task.Description || historical.Mandate.Acceptance != task.Acceptance {
				t.Fatalf("task or mandate history changed after correction: %+v, %v", historical, err)
			}
			facts, err := f.s.ThreadState(f.ctx, a)
			if err != nil || !slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool { return fact.SourceMessageID == kept.ID }) ||
				(moved.ID != "" && slices.ContainsFunc(facts, func(fact domain.ThreadFact) bool { return fact.SourceMessageID == moved.ID })) {
				t.Fatalf("unexpected confirmed sources in the original topic: %+v, %v", facts, err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			ordinary := nextRun(t, f.p)
			if tc.move == constraint && (strings.Contains(ordinary.Prompt, constraint) || strings.Contains(ordinary.Prompt, string(moved.ID))) {
				t.Fatalf("ordinary task prompt still contains the corrected constraint: %s", ordinary.Prompt)
			}
			prompt := captureSourceVerification(t, f, a, *task, owner, verifier)
			for _, want := range []string{request, kept.Content, string(kept.ID)} {
				if !strings.Contains(prompt, want) {
					t.Errorf("verifier prompt omitted the in-scope input %q: %s", want, prompt)
				}
			}
			for text, source := range sources {
				if text == tc.move {
					if strings.Contains(prompt, text) || strings.Contains(prompt, string(source.ID)) {
						t.Errorf("verifier prompt includes corrected source %q", text)
					}
				} else if !strings.Contains(prompt, text) || !strings.Contains(prompt, string(source.ID)) {
					t.Errorf("verifier prompt omitted the in-scope input %q: %s", text, prompt)
				}
			}
		})
	}
}

func TestIndependentVerifierUsesPreparationTaskSources(t *testing.T) {
	f, owner, verifier, a, b := verifierSourceFixture(t, true)
	kept := f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "必须列出记录来源", Routing: domain.RoutePublic}, key("kept constraint")).Message
	moved := f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "补充约束：标记待归档的编号", Routing: domain.RoutePublic}, key("moved constraint")).Message
	f.seedThreadFact(t, kept, domain.ThreadConstraint, 4)
	f.seedThreadFact(t, moved, domain.ThreadConstraint, 4)
	parent := f.routedMessage(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "请整理样本报告", RecipientMemberIDs: []domain.ID{owner.ID}}, key("parent report"),
		fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "整理样本报告"})
	if parent.Task == nil || !strings.Contains(parent.Task.Description, moved.Content) {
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
	correctFactSource(t, f, moved, b)
	nextRun(t, f.p)
	nextRun(t, f.p)
	prompt := captureSourceVerification(t, f, a, child, owner, verifier)
	for _, want := range []string{input.Title, description, acceptance, kept.Content, string(kept.ID)} {
		if !strings.Contains(prompt, want) {
			t.Errorf("preparation verifier omitted %q: %s", want, prompt)
		}
	}
	if strings.Contains(prompt, moved.Content) || strings.Contains(prompt, string(moved.ID)) {
		t.Errorf("preparation verifier prompt includes corrected parent source %q", moved.Content)
	}
}

func TestIndependentVerifierUsesRepairTaskSources(t *testing.T) {
	f, owner, verifier, a, b := verifierSourceFixture(t, true)
	publish := func(text string) domain.Message {
		return f.message(t, domain.MessageInput{ThreadID: a.ThreadID, Content: text, Routing: domain.RoutePublic}, key(text)).Message
	}
	const goal = "列出东区专有样本"
	const acceptance = "核对清单中的批次与序号"
	const reason = "补齐缺失的批次"
	moved := publish("目标：" + goal)
	criterion := publish("验收：" + acceptance)
	kept := publish("必须保留样本登记时间")
	f.seedThreadFact(t, kept, domain.ThreadConstraint, 4)
	parent := f.routedMessage(t, domain.MessageInput{ThreadID: a.ThreadID, Content: "按刚才讨论的开始做", RecipientMemberIDs: []domain.ID{owner.ID}}, key("parent report"),
		fixtureRouteSpec{Intent: routeproposal.BeginWork, Goal: goal, ObjectiveText: moved.Content, AcceptanceText: criterion.Content, AcceptanceQuote: acceptance})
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
	correctFactSource(t, f, moved, b)
	nextRun(t, f.p)
	prompt := captureSourceVerification(t, f, a, repair.Task, owner, verifier)
	for _, want := range []string{reason, acceptance, string(criterion.ID), kept.Content, string(kept.ID)} {
		if !strings.Contains(prompt, want) {
			t.Errorf("repair verifier omitted %q: %s", want, prompt)
		}
	}
	if strings.Contains(prompt, goal) || strings.Contains(prompt, string(moved.ID)) {
		t.Errorf("repair verifier prompt includes corrected parent source %q", goal)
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
	a := f.publicTopicMessage(t, "新话题：整理样本", "整理样本", "report topic").Message.Scope
	b := f.publicTopicMessage(t, "新话题：其他样本", "其他样本", "other topic").Message.Scope
	return f, owner, verifier, a, b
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
