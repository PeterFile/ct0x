package platform_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

const capacityClue = "导出偶尔只有表头"

func investigationInput(report domain.ID, requestKey string) domain.ToolCreateTaskInput {
	return domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: requestKey},
		SourceMessageID: report, WorkspaceNeed: domain.ReadOnlyInvestigation,
		Title: "只读调查报告", Acceptance: "提交调查发现、证据来源和仍需核实的问题"}
}

func proposeInvestigation(ctx context.Context, s *platform.Service, id domain.ExecutionIdentity, report domain.ID, requestKey string) error {
	input := investigationInput(report, requestKey)
	out, err := s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolCreateTask, PayloadSHA256: key(requestKey).PayloadSHA256, Input: input})
	if err != nil {
		return err
	}
	result := out.(domain.MessageResult)
	if result.Message.ID != report || result.Task != nil || result.Decision != nil || len(result.Deliveries) != 0 {
		return fmt.Errorf("proposal did not retain only the original report: %+v", result)
	}
	return nil
}

func publishInvestigationReport(ctx context.Context, s *platform.Service, id domain.ExecutionIdentity, report, requestKey string) (domain.Message, error) {
	input := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: requestKey}, Content: report}
	out, err := s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key(requestKey).PayloadSHA256, Input: input})
	if err != nil {
		return domain.Message{}, err
	}
	result := out.(domain.MessageResult)
	if result.Message.ID == "" || result.Task != nil || result.Decision != nil || len(result.Deliveries) != 0 {
		return domain.Message{}, fmt.Errorf("public report made an unsolicited assignment: %+v", result)
	}
	return result.Message, nil
}

func requestInvestigationReport(t *testing.T, f fixture, scope domain.Scope, reporter domain.ID, content, requestKey string) domain.Message {
	t.Helper()
	result := f.routedMessage(t, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{reporter}}, key(requestKey), fixtureRouteSpec{Intent: routeproposal.Discuss})
	if result.Message.Scope != scope || result.Message.Route == nil || result.Message.Route.Status != domain.MessageRouteResolved ||
		result.Task != nil || result.Decision != nil || len(result.Deliveries) != 1 || result.Deliveries[0].RecipientMemberID != reporter {
		t.Fatalf("report prompt did not route as a discussion for the specified reporter: %+v", result)
	}
	return result.Message
}

func waitForInvestigationWorkerRun(t *testing.T, count int, load func() []domain.AgentRun) domain.AgentRun {
	t.Helper()
	var last []domain.AgentRun
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		last = load()
		if len(last) == count && last[0].State == domain.RunSucceeded && last[0].Attempt != nil {
			return last[0]
		}
		time.Sleep(15 * time.Millisecond)
	}
	states := make([]domain.RunState, 0, len(last))
	for _, run := range last {
		states = append(states, run.State)
	}
	t.Fatalf("timed out waiting for %d investigation worker runs with a successful latest attempt, states=%v", count, states)
	return domain.AgentRun{}
}

func TestDepartedReporterCannotAdmitInvestigation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tasks int
	}{{"available capacity", 0}, {"full capacity", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			api := libraryAPI(t, f)
			reporter := f.member(t, "原报告人", domain.Temporary)
			worker := f.member(t, "调查人", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "investigation grant")
			scope := f.scope
			p, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
				MaxAdmissions: 1, Investigation: &domain.InvestigationRule{Keywords: []string{capacityClue}, MemberID: worker.ID,
					ReadGrantIDs: []domain.ID{grant.ID}}}, key("investigation rule"))
			if err != nil {
				t.Fatal(err)
			}
			var blocker domain.Task
			if tc.tasks > 0 {
				blocker, err = f.s.CreateTask(f.ctx, scope, domain.TaskInput{Title: "占用调查容量", Acceptance: "提交证据"}, key("fill capacity"))
				if err != nil {
					t.Fatal(err)
				}
			}
			finish := make(chan struct{})
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if id.MemberID == reporter.ID {
					select {
					case <-finish:
					case <-ctx.Done():
						return domain.ExecutionReceipt{State: domain.RunAborted, Process: process}, nil
					}
				}
				end := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &end}
				if id.MemberID == reporter.ID {
					receipt.Text = capacityClue
				} else if id.TaskID == "" {
					report, err := publishInvestigationReport(ctx, f.s, id, capacityClue, "active-reporter-message")
					if err != nil {
						return receipt, err
					}
					result, err := policyMCP[domain.MessageResult](t, api, req.MCPToken, domain.ToolCreateTask,
						investigationInput(report.ID, "active-reporter-proposal"))
					if err != nil || result.Message.ID != report.ID || result.Task != nil || len(result.Deliveries) != 0 {
						return receipt, fmt.Errorf("valid MCP proposal did not preserve the report: %+v, %v", result, err)
					}
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			requestInvestigationReport(t, f, scope, reporter.ID, "记录这次观察。", "reporter prompt")
			request := nextRun(t, f.p)
			var identity domain.ExecutionIdentity
			waitFor(t, func() bool {
				var err error
				identity, err = f.s.AuthenticateMember(f.ctx, request.MCPToken)
				return err == nil && identity.MemberID == reporter.ID && identity.TaskID == ""
			})
			send := func(content, messageKey string) (domain.MessageResult, error) {
				return policyMCP[domain.MessageResult](t, api, request.MCPToken, domain.ToolSendMessage,
					domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: messageKey}, Content: content})
			}
			previous, err := send("开始查看导出现象。", "report-before-departure")
			if err != nil || previous.Message.ID == "" {
				t.Fatalf("active reporter's message failed: %+v, %v", previous, err)
			}
			left, err := f.s.LeaveMember(f.ctx, f.scope, reporter.ID, key("reporter left"))
			if err != nil || left.Status != domain.MemberLeft {
				t.Fatalf("reporter did not leave: %+v, %v", left, err)
			}
			if _, err := send(capacityClue, "report-after-departure"); !errors.Is(err, domain.Forbidden) {
				t.Errorf("departed reporter's member tool returned %v, want forbidden", err)
			}
			if _, err := policyMCP[domain.MessageResult](t, api, request.MCPToken, domain.ToolCreateTask,
				investigationInput(previous.Message.ID, "proposal-after-departure")); !errors.Is(err, domain.Forbidden) {
				t.Errorf("departed reporter's task proposal returned %v, want forbidden", err)
			}
			close(finish)
			var run domain.AgentRun
			waitFor(t, func() bool {
				var err error
				run, err = f.s.AgentRun(f.ctx, identity.TurnID)
				return err == nil && run.State == domain.RunSucceeded
			})
			if run.Receipt == nil || run.Receipt.Text != capacityClue || run.Reply == nil || run.Reply.Content != capacityClue ||
				run.Reply.SenderID != reporter.ID || len(run.Messages) != 1 || run.Messages[0].ID != previous.Message.ID {
				t.Fatalf("original tool message or late successful receipt disappeared after departure: %+v", run)
			}
			tasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != tc.tasks {
				t.Fatalf("departed reporter's receipt admitted a new investigation: %+v, %v", tasks.Items, err)
			}
			if blocker.ID != "" {
				if _, err := f.s.CancelTask(f.ctx, scope, blocker.ID, "释放测试容量", key("release capacity")); err != nil {
					t.Fatal(err)
				}
			}
			requestInvestigationReport(t, f, scope, worker.ID, "记录这次观察。", "active reporter prompt")
			investigation := waitForInvestigationWorkerRun(t, 2, func() []domain.AgentRun {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				if err != nil {
					t.Fatal(err)
				}
				return runs.Items
			})
			if investigation.Trigger == nil || investigation.Trigger.ReplyToMessageID == "" {
				t.Fatal("the investigation run omitted the original report reference")
			}
			history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: investigation.Trigger.ReplyToMessageID})
			if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != worker.ID || history.Items[0].Content != capacityClue {
				t.Fatalf("the investigation run referenced a different report: %+v, %v", history, err)
			}
			task, taskErr := f.s.Task(f.ctx, scope, investigation.Attempt.TaskID)
			tasks, listErr := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
			if err := errors.Join(taskErr, listErr); err != nil || len(tasks.Items) != tc.tasks+1 || task.WorkspaceWrite || task.Mandate == nil ||
				task.Mandate.OriginMessageID != investigation.Trigger.ReplyToMessageID || task.Mandate.PolicyRevision != p.Revision ||
				!slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("next active reporter did not get exactly one scoped read-only investigation: %+v, %v", task, err)
			}
		})
	}
}

func TestInvestigationRetriesAfterCapacityReceipt(t *testing.T) {
	for _, mode := range []string{"explicit proposal", "retried proposal"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			blocker := f.member(t, "存量任务负责人", domain.Permanent)
			reporter := f.member(t, "线索报告人", domain.Permanent)
			worker := f.member(t, "调查负责人", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "capacity investigation directory")
			_ = writeGrant(t, f, worker.ID, "capacity unrelated directory")
			if err := os.WriteFile(filepath.Join(grant.Root, "sample.csv"), []byte("name,amount\n"), 0600); err != nil {
				t.Fatal(err)
			}
			scope := f.scope
			policy, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
				AllowAutoText: true, MaxAdmissions: 1, Investigation: &domain.InvestigationRule{Keywords: []string{capacityClue},
					MemberID: worker.ID, ReadGrantIDs: []domain.ID{grant.ID}}}, key("capacity rule"))
			if err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/v1/projects/%s/channels/%s", scope.ProjectID, scope.ChannelID)
			tasks := func() []domain.Task {
				var page domain.Page[domain.Task]
				consoleREST(t, f, path+"/tasks", &page)
				return page.Items
			}
			runs := func(member domain.ID) []domain.AgentRun {
				var page domain.Page[domain.AgentRun]
				consoleREST(t, f, "/api/v1/me/agent-runs?member_id="+string(member), &page)
				return page.Items
			}
			release := make(chan struct{})
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (receipt domain.ExecutionReceipt, err error) {
				at := time.Now().UTC()
				receipt = domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at}
				defer func() {
					end := time.Now().UTC()
					receipt.FinishedAt = &end
				}()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				switch id.MemberID {
				case blocker.ID:
					select {
					case <-release:
						receipt.State, receipt.Reason = domain.RunAborted, "offline blocker cancellation receipt"
					case <-ctx.Done():
						return domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}, ctx.Err()
					}
				case reporter.ID:
					receipt.Reason = "offline reporter success receipt"
					report, err := publishInvestigationReport(ctx, f.s, id, capacityClue, "capacity-member-report")
					if err != nil {
						return receipt, err
					}
					if err := proposeInvestigation(ctx, f.s, id, report.ID, "capacity-proposal"); err != nil {
						return receipt, err
					}
					if mode == "retried proposal" {
						replay, err := publishInvestigationReport(ctx, f.s, id, capacityClue, "capacity-member-report")
						if err != nil || report.ID != replay.ID {
							return receipt, fmt.Errorf("member tool did not preserve the original report on request retry: %v", err)
						}
						if err := proposeInvestigation(ctx, f.s, id, report.ID, "capacity-proposal"); err != nil {
							return receipt, err
						}
						return receipt, proposeInvestigation(ctx, f.s, id, report.ID, "capacity-proposal-new-key")
					}
				case worker.ID:
					receipt.Reason = "offline investigation success receipt"
					_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolReadWorkspaceFile,
						Input: domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "sample.csv"}})
					if err != nil {
						return receipt, err
					}
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			request := f.routedMessage(t, domain.MessageInput{Content: "请整理历史样本，给出清单。"}, key("capacity blocker"), fixtureRouteSpec{Intent: routeproposal.NewWork, SpeakerNames: []string{blocker.Name}})
			if request.Task == nil || request.Decision != nil {
				t.Fatal("the blocker did not enter the topic as authorized work")
			}
			waitFor(t, func() bool {
				logs := runs(blocker.ID)
				return len(logs) == 1 && logs[0].State == domain.RunRunning && logs[0].Attempt != nil && logs[0].Attempt.TaskID == request.Task.ID
			})
			requestInvestigationReport(t, f, scope, reporter.ID, "把已知现象记在这里。", "capacity reporter prompt")
			waitFor(t, func() bool {
				logs := runs(reporter.ID)
				return len(logs) == 1 && logs[0].State == domain.RunSucceeded && logs[0].Receipt != nil && logs[0].Receipt.Reason == "offline reporter success receipt"
			})
			history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: capacityClue})
			if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != reporter.ID {
				t.Fatalf("want one visible member clue before capacity closes, got %+v: %v", history.Items, err)
			}
			clue := history.Items[0]
			if items := tasks(); len(items) != 1 || len(runs(worker.ID)) != 0 {
				t.Fatal("the member's visible clue exceeded the topic's capacity")
			}
			cancelCapacityTask(t, f, path, request.Task.ID)
			time.Sleep(600 * time.Millisecond)
			logs := runs(blocker.ID)
			if len(logs) != 1 || logs[0].State != domain.RunCancelRequested || logs[0].Receipt != nil || len(tasks()) != 1 || len(runs(worker.ID)) != 0 {
				t.Fatal("requesting cancellation released admission capacity before the terminal receipt")
			}
			t.Logf("visible source %s; blocker %s still cancel_requested; one task and zero investigation runs", clue.ID, request.Task.ID)
			close(release)
			waitFor(t, func() bool {
				logs := runs(blocker.ID)
				return len(logs) == 1 && logs[0].State == domain.RunAborted && logs[0].Receipt != nil && logs[0].Receipt.FinishedAt != nil &&
					logs[0].Receipt.Reason == "offline blocker cancellation receipt"
			})
			t.Log("blocker aborted receipt is visible; waiting for the original clue to create and run an investigation")
			var admitted domain.Task
			for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
				if items := tasks(); len(items) == 2 {
					admitted = items[0]
					break
				}
			}
			if admitted.ID == "" || admitted.ID == request.Task.ID {
				t.Fatalf("capacity closed but no task became visible for the original clue %s", clue.ID)
			}
			var task domain.TaskDetails
			consoleREST(t, f, path+"/tasks/"+string(admitted.ID), &task)
			if task.WorkspaceWrite || task.Title != "只读调查："+capacityClue || task.Mandate == nil || task.Mandate.OriginMessageID != clue.ID ||
				task.Mandate.PolicyRevision != policy.Revision || task.Mandate.AuthorityKind != domain.PolicyAuthority ||
				!slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) || task.AssigneeMemberID != worker.ID || task.Mandate.AssigneeMemberID != worker.ID {
				t.Fatalf("released capacity changed the source, policy, assignee or directory: %+v", task)
			}
			executed := waitForInvestigationWorkerRun(t, 1, func() []domain.AgentRun {
				return runs(worker.ID)
			})
			if executed.Attempt.TaskID != admitted.ID {
				t.Fatalf("worker completed task %s, want %s", executed.Attempt.TaskID, admitted.ID)
			}
			var detail domain.AgentRun
			consoleREST(t, f, "/api/v1/me/agent-runs/"+string(executed.ID), &detail)
			if detail.Receipt == nil || detail.Receipt.FinishedAt == nil || detail.Receipt.Reason != "offline investigation success receipt" ||
				detail.Trigger == nil || detail.Trigger.ReplyToMessageID != clue.ID || len(detail.Reads) != 1 || detail.Reads[0].GrantID != grant.ID || detail.Reads[0].Path != "sample.csv" {
				t.Fatalf("the investigation did not run with the original clue and expected scoped read: %+v", detail)
			}
			t.Logf("task %s and successful run %s are visible with original source %s and one scoped file read", admitted.ID, executed.ID, clue.ID)
			task, err = f.s.Task(f.ctx, scope, admitted.ID)
			if err != nil || task.Status != domain.TaskCompleted || task.Assignment != nil || task.CompletedAttemptID != executed.Attempt.ID {
				t.Fatalf("调查结束后仍占用容量 %v", err)
			}
			time.Sleep(600 * time.Millisecond)
			if len(tasks()) != 2 || len(runs(worker.ID)) != 1 {
				t.Fatal("the consumed clue admitted or ran another task after completion")
			}
		})
	}
}

func cancelCapacityTask(t *testing.T, f fixture, path string, task domain.ID) {
	t.Helper()
	api, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://"+api.Addr+path+"/tasks/"+string(task)+"/cancel", strings.NewReader(`{"reason":"测试停止"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "cancel-capacity-"+string(task))
	res := httptest.NewRecorder()
	api.Handler.ServeHTTP(res, req)
	if res.Code != http.StatusAccepted {
		t.Fatalf("task cancellation status=%d, body=%s", res.Code, res.Body.String())
	}
}

func TestInvestigationCapacityReplayUsesCurrentScopeAndAuthority(t *testing.T) {
	const secondClue = "导出日期缺少时区"
	for _, scenario := range []string{"restart and FIFO", "revoked grant", "replaced policy", "later hold", "worker left", "reporter left"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			reporter := f.member(t, "报告人", domain.Permanent)
			worker := f.member(t, "调查人", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "replay directory")
			_ = writeGrant(t, f, worker.ID, "different active directory")
			scope := f.scope
			other := sliceChannel(t, f, false)
			in := domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, MaxAdmissions: 1,
				Investigation: &domain.InvestigationRule{Keywords: []string{capacityClue, secondClue}, MemberID: worker.ID, ReadGrantIDs: []domain.ID{grant.ID}}}
			savePolicy := func(label string) {
				t.Helper()
				if _, err := f.s.SavePolicy(f.ctx, scope, in, key(label)); err != nil {
					t.Fatal(err)
				}
			}
			savePolicy("replay rule")
			blocker, err := f.s.CreateTask(f.ctx, scope, domain.TaskInput{Title: "已占用的工作", Acceptance: "提交证据"}, key("replay cap"))
			if err != nil {
				t.Fatal(err)
			}
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunFailed, Process: process, AcceptedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				if id.MemberID == reporter.ID && strings.Contains(req.Prompt, "记录已知问题。") {
					for _, clue := range []string{capacityClue, "再次核对：" + capacityClue, secondClue} {
						report, err := publishInvestigationReport(ctx, f.s, id, clue, clue)
						if err != nil {
							return receipt, err
						}
						if err := proposeInvestigation(ctx, f.s, id, report.ID, "proposal-"+string(report.ID)); err != nil {
							return receipt, err
						}
					}
				}
				end := time.Now().UTC()
				receipt.State, receipt.FinishedAt = domain.RunSucceeded, &end
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			requestInvestigationReport(t, f, scope, reporter.ID, "记录已知问题。", "replay trigger")
			queue := func() (pending []domain.DispatchIntent) {
				t.Helper()
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					var err error
					pending, err = r.DispatchQueue(10, 0)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return pending
			}
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, scope, reporter.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded
			})
			var pending []domain.DispatchIntent
			waitFor(t, func() bool {
				pending = queue()
				return len(pending) == 2 && pending[0].Investigation != nil && pending[1].Investigation != nil &&
					pending[0].Investigation.Condition >= 0 && pending[1].Investigation.Condition >= 0
			})
			if len(pending) != 2 {
				t.Fatalf("want two distinct pending clues after the report, got %d", len(pending))
			}
			history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: pending[0].MessageID})
			if err != nil || len(history.Items) != 1 || history.Items[0].Content != capacityClue {
				t.Fatalf("queued investigation did not retain the first report: %v", err)
			}
			var want []domain.ID
			switch scenario {
			case "restart and FIFO":
				other.routedMessage(t, domain.MessageInput{Content: "先不要执行。"}, key("hold the other channel"),
					fixtureRouteSpec{Intent: routeproposal.HoldWork})
				reopenFixture(t, &f)
				if err := f.s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				if restored := queue(); len(restored) != 2 || restored[0].MessageID != pending[0].MessageID || restored[1].MessageID != pending[1].MessageID {
					t.Fatal("the ordered original clues were not restored from disk")
				}
				want = []domain.ID{pending[0].MessageID, pending[1].MessageID}
			case "revoked grant":
				if _, err := f.s.RevokeGrant(f.ctx, f.scope, grant.ID, key("revoke investigation directory")); err != nil {
					t.Fatal(err)
				}
			case "replaced policy":
				in.DiscussionBudget = 2
				savePolicy("replace the enabled policy with the same investigation grant")
			case "later hold":
				f.routedMessage(t, domain.MessageInput{Content: "先不要执行。"}, key("hold pending investigation"),
					fixtureRouteSpec{Intent: routeproposal.HoldWork})
				f.message(t, domain.MessageInput{Content: "补记一下时间。"}, key("ordinary comment after hold"))
			case "worker left", "reporter left":
				leaving := worker.ID
				if scenario == "reporter left" {
					leaving = reporter.ID
				}
				if _, err := f.s.LeaveMember(f.ctx, f.scope, leaving, key("leave while queued")); err != nil {
					t.Fatal(err)
				}
			}
			path := fmt.Sprintf("/api/v1/projects/%s/channels/%s", scope.ProjectID, scope.ChannelID)
			cancelCapacityTask(t, f, path, blocker.ID)
			if len(want) > 0 {
				var completed []domain.AgentRun
				waitForInvestigationWorkerRun(t, len(want), func() []domain.AgentRun {
					runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
					if err != nil {
						t.Fatal(err)
					}
					completed = runs.Items
					return completed
				})
				for i, source := range want {
					run := completed[len(completed)-1-i]
					if run.State != domain.RunSucceeded || run.Attempt == nil || run.Trigger == nil || run.Trigger.ReplyToMessageID != source {
						t.Fatalf("调查次序或来源错误 %d", i)
					}
					task, err := f.s.Task(f.ctx, scope, run.Attempt.TaskID)
					if err != nil || task.Status != domain.TaskCompleted || task.Assignment != nil || task.CompletedAttemptID != run.Attempt.ID {
						t.Fatalf("调查未按当前尝试完成 %d，%v", i, err)
					}
				}
			}
			waitFor(t, func() bool { return len(queue()) == 0 })
			var tasks domain.Page[domain.Task]
			var runs domain.Page[domain.AgentRun]
			consoleREST(t, f, path+"/tasks", &tasks)
			consoleREST(t, f, "/api/v1/me/agent-runs?member_id="+string(worker.ID), &runs)
			if len(tasks.Items) != 1+len(want) || len(runs.Items) != len(want) {
				t.Fatalf("replay left %d tasks and %d runs, want %d tasks and %d runs", len(tasks.Items), len(runs.Items), 1+len(want), len(want))
			}
			if scenario == "reporter left" {
				history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: pending[0].MessageID})
				if err != nil || len(history.Items) != 1 || history.Items[0].SenderID != reporter.ID {
					t.Fatalf("discarding a queued investigation lost the departed member's message: %+v, %v", history.Items, err)
				}
			}
			t.Logf("after the queue settled, API shows %d investigation tasks and %d worker runs", len(tasks.Items)-1, len(runs.Items))
		})
	}
}

func holdInvestigationCapacity(ctx context.Context, s *platform.Service, id domain.ExecutionIdentity) error {
	input := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "wait-for-capacity"}, TaskID: id.TaskID, Question: "是否保留原始样本？"}
	_, err := s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, PayloadSHA256: key("wait-for-capacity").PayloadSHA256, Input: input})
	return err
}

func TestDeferredInvestigationRespectsDiscussionHoldAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name, content                 string
		discussion, paused, taskInput bool
	}{
		{name: "bare hold", content: "先不要执行。", paused: true},
		{name: "mixed discussion and hold", content: "只讨论，先不要执行。", discussion: true, paused: true},
		{name: "discussion only", content: "只讨论", discussion: true},
		{name: "quoted hold", content: "只讨论，引用“先不要执行。”", discussion: true},
		{name: "single quoted hold", content: "只讨论旧日志：'当时已取消。先不要执行。'。", discussion: true},
		{name: "hold after possessive", content: "只讨论 users' notes，先不要执行。", discussion: true, paused: true},
		{name: "task input", content: "只讨论这个任务的方案，先不要执行。", taskInput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			reporter := f.member(t, "报告人", domain.Permanent)
			discussant := f.member(t, "讨论成员", domain.Permanent)
			worker := f.member(t, "调查人", domain.Permanent)
			scope := f.scope
			grant, err := f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: worker.ID, Root: t.TempDir(),
				Scope: domain.ReadOnly}, key("investigation directory"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, AllowAutoText: true,
				MaxAdmissions: 1, Investigation: &domain.InvestigationRule{Keywords: []string{capacityClue},
					MemberID: worker.ID, ReadGrantIDs: []domain.ID{grant.ID}}}, key("investigation policy")); err != nil {
				t.Fatal(err)
			}
			request := f.routedMessage(t, domain.MessageInput{Content: "请整理已知情况，只引用群消息。"}, key("fill capacity"), fixtureRouteSpec{Intent: routeproposal.NewWork, SpeakerNames: []string{discussant.Name}})
			setChatDefault(t, f, discussant.ID, "choose after admission")
			blocker := request.Task
			if blocker == nil || blocker.Status != domain.TaskOpen {
				t.Fatalf("admission capacity was not occupied by open work: %+v", request)
			}
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, Text: "收到。"}
				if id.TaskID == blocker.ID {
					return receipt, holdInvestigationCapacity(ctx, f.s, id)
				}
				if id.MemberID == reporter.ID && strings.Contains(req.Prompt, "记录已知现象。") {
					report, err := publishInvestigationReport(ctx, f.s, id, capacityClue, "hold-report")
					if err != nil {
						return receipt, err
					}
					return receipt, proposeInvestigation(ctx, f.s, id, report.ID, "hold-proposal")
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			trigger := requestInvestigationReport(t, f, scope, reporter.ID, "记录已知现象。", "reporter prompt")
			queue := func() []domain.DispatchIntent {
				t.Helper()
				var items []domain.DispatchIntent
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					var err error
					items, err = r.DispatchQueue(10, 0)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return items
			}
			var original domain.DispatchIntent
			waitFor(t, func() bool {
				items := queue()
				if len(items) != 1 || items[0].Investigation == nil || items[0].Investigation.Condition < 0 {
					return false
				}
				runs, err := f.s.AgentRuns(f.ctx, scope, discussant.ID, domain.PageQuery{})
				if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunSucceeded ||
					runs.Items[0].Attempt == nil || runs.Items[0].Attempt.TaskID != blocker.ID {
					return false
				}
				original = items[0]
				return true
			})
			tasks, err := f.s.Tasks(f.ctx, scope, domain.PageQuery{})
			if err != nil || len(tasks.Items) != 1 || tasks.Items[0].ID != blocker.ID {
				t.Fatalf("expected saturated capacity and only the blocker task after the report: %+v, %v", tasks.Items, err)
			}
			clue := original.MessageID
			t.Logf("one open task fills the admission limit; classified investigation for clue %s is pending", clue)
			requirePending := func() {
				t.Helper()
				items := queue()
				if len(items) != 1 || items[0].MessageID != clue || items[0].Scope != scope ||
					items[0].Sequence != original.Sequence || items[0].Investigation == nil ||
					*items[0].Investigation != *original.Investigation {
					t.Fatalf("original classified investigation did not survive restart: %+v", items)
				}
			}

			reopenFixture(t, &f)
			requirePending()
			var userMessageID domain.ID
			if tc.taskInput {
				input, err := f.s.AddWorkInput(f.ctx, scope, blocker.ID, domain.WorkInput{Content: tc.content}, key("input for blocker"))
				if err != nil || input.TaskID != blocker.ID || input.SourceMessageID == "" {
					t.Fatalf("task-scoped input was not attached to the blocker: %+v, %v", input, err)
				}
				userMessageID = input.SourceMessageID
			} else {
				sent := f.routedMessage(t, domain.MessageInput{Content: tc.content, RecipientMemberIDs: []domain.ID{discussant.ID}},
					key("later user message"), fixtureRouteSpec{Intent: routeproposal.Discuss})
				if sent.Task != nil || sent.Decision != nil || sent.Message.Route == nil ||
					sent.Message.Route.Status != domain.MessageRouteResolved || sent.Message.WorkHold != tc.paused {
					t.Fatalf("message did not preserve the proposed discussion or pause without authorizing work: route=%+v, result=%+v", sent.Message.Route, sent)
				}
				if len(sent.Deliveries) != 1 || sent.Deliveries[0].RecipientMemberID != discussant.ID {
					t.Fatalf("unexpected delivery of the later discussion or pause: %+v", sent.Deliveries)
				}
				userMessageID = sent.Message.ID
			}
			reopenFixture(t, &f)
			requirePending()
			history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: userMessageID})
			if err != nil || len(history.Items) != 1 || history.Items[0].Content != tc.content {
				t.Fatalf("later user message did not survive restart: %+v, %v", history.Items, err)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				report, err := r.Message(scope, clue)
				if err != nil {
					return err
				}
				if report.SenderID != reporter.ID || report.SourceKind != domain.SourceMember || report.Content != capacityClue {
					return fmt.Errorf("original report did not survive restart: %+v", report)
				}
				blocked, err := r.InvestigationSourceBlocked(scope, clue, trigger)
				if err != nil {
					return err
				}
				if blocked != tc.paused {
					return fmt.Errorf("durable pause applied to the original report = %t, want %t", blocked, tc.paused)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if cancelled, err := f.s.CancelTask(f.ctx, scope, blocker.ID, "释放测试容量", key("release capacity")); err != nil ||
				cancelled.Status != domain.TaskCancelled {
				t.Fatalf("failed to release admission capacity: %+v, %v", cancelled, err)
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(queue()) == 0 })
			if tc.discussion {
				var discussion domain.AgentRun
				waitFor(t, func() bool {
					runs, err := f.s.AgentRuns(f.ctx, scope, "", domain.PageQuery{})
					if err != nil {
						t.Fatal(err)
					}
					for _, run := range runs.Items {
						if run.Trigger != nil && run.Trigger.ID == userMessageID && run.Receipt != nil {
							discussion = run
							return true
						}
					}
					return false
				})
				if discussion.State != domain.RunSucceeded || discussion.Attempt != nil || discussion.Reply == nil {
					t.Errorf("the later message did not get a discussion-only response: state=%s, attempt=%t, reply=%t",
						discussion.State, discussion.Attempt != nil, discussion.Reply != nil)
				}
			}
			tasks, err = f.s.Tasks(f.ctx, scope, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.paused {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				if err != nil || len(tasks.Items) != 1 || len(runs.Items) != 0 {
					t.Fatalf("released capacity created %d investigation tasks and %d worker runs: %v", len(tasks.Items)-1, len(runs.Items), err)
				}
				t.Log("released capacity settled the pending clue with zero investigation tasks or runs")
				return
			}
			if len(tasks.Items) != 2 {
				t.Fatalf("released capacity should admit one investigation, got %d", len(tasks.Items)-1)
			}
			investigation := tasks.Items[0]
			if investigation.ID == blocker.ID {
				investigation = tasks.Items[1]
			}
			work, err := f.s.Task(f.ctx, scope, investigation.ID)
			if err != nil || work.WorkspaceWrite || work.Mandate == nil || work.Mandate.OriginMessageID != clue ||
				!slices.Equal(work.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("released capacity should admit the original clue as read-only work: %+v, %v", work, err)
			}
			waitFor(t, func() bool {
				runs, err := f.s.AgentRuns(f.ctx, scope, worker.ID, domain.PageQuery{})
				return err == nil && slices.ContainsFunc(runs.Items, func(run domain.AgentRun) bool {
					return run.State == domain.RunSucceeded && run.Attempt != nil && run.Attempt.TaskID == work.ID
				})
			})
			t.Log("released capacity admitted the original clue and ran one read-only investigation")
		})
	}
}

func reopenFixture(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.db, f.s = db, s
}

func TestQueuedInvestigationPromptIncludesFullScopedSourceReport(t *testing.T) {
	f := newFixture(t)
	reporter := f.member(t, "线索报告员", domain.Permanent)
	discussant := f.member(t, "占位执行员", domain.Permanent)
	worker, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
		Name: "只读调查员", Role: "调查", ProviderID: "test", Lifecycle: domain.Permanent,
		Tools: []domain.ToolName{domain.ToolReadTaskProgress},
	}, key("inv-worker-no-history"))
	if err != nil {
		t.Fatal(err)
	}
	const keyword = "出口异常"
	const tailEvidence = "TAIL_REPRO_CONDITION_8472"
	longReport := keyword + "：" + strings.Repeat("样本背景说明", 50) + "关键复现条件=" + tailEvidence

	scope := f.scope
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{
		Tier: domain.ReadOnlyCollab, Enabled: true, AllowAutoText: true, AllowPreparation: true,
		MaxAdmissions: 1, Investigation: &domain.InvestigationRule{Keywords: []string{keyword}, MemberID: worker.ID},
	}, key("inv-policy")); err != nil {
		t.Fatal(err)
	}
	blockerMsg := f.routedMessage(t, domain.MessageInput{Content: "请帮我整理当前进度报告。"}, key("inv-blocker"), fixtureRouteSpec{Intent: routeproposal.NewWork, SpeakerNames: []string{discussant.Name}})
	if blockerMsg.Task == nil {
		t.Fatal("expected blocking task to saturate admission capacity")
	}
	blockerID := blockerMsg.Task.ID

	type taskRequest struct {
		taskID domain.ID
		prompt string
	}
	requests := make(chan taskRequest, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "inv-" + string(req.SessionID)}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if id.TaskID == blockerID {
			if err := holdInvestigationCapacity(ctx, f.s, id); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		if id.MemberID == reporter.ID {
			report, err := publishInvestigationReport(ctx, f.s, id, longReport, "long-clue")
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			if err := proposeInvestigation(ctx, f.s, id, report.ID, "long-clue-proposal"); err != nil {
				return domain.ExecutionReceipt{}, err
			}
		}
		if id.MemberID == worker.ID && id.TaskID != "" {
			requests <- taskRequest{taskID: id.TaskID, prompt: req.Prompt}
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "inv-" + string(req.SessionID), AcceptedAt: &at, FinishedAt: &at}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitProviderRun(t, f, discussant.ID, domain.RunSucceeded)

	requestInvestigationReport(t, f, scope, reporter.ID, "请报告发现的现象。", "ask-reporter")
	waitProviderRun(t, f, reporter.ID, domain.RunSucceeded)
	var queued []domain.DispatchIntent
	waitFor(t, func() bool {
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			var err error
			queued, err = r.DispatchQueue(10, 0)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return len(queued) == 1 && queued[0].Investigation != nil && queued[0].Investigation.Condition >= 0
	})
	reportID := queued[0].MessageID

	chat := f.message(t, domain.MessageInput{
		Content: "后续无关进展消息 01", RecipientMemberIDs: []domain.ID{worker.ID},
	}, key("noise-01"))
	if run := waitForContextRun(t, f, scope, worker.ID, chat.Message.ID); run.TaskID != "" {
		t.Fatalf("ordinary chat unexpectedly ran as task %s", run.TaskID)
	}
	for i := 2; i <= 55; i++ {
		runtimeFixtureTimelineNote(t, f, scope, fmt.Sprintf("后续无关进展消息 %02d", i))
	}

	if _, err := f.s.CancelTask(f.ctx, scope, blockerID, "释放调查容量", key("release-inv-cap")); err != nil {
		t.Fatal(err)
	}

	select {
	case req := <-requests:
		task, err := f.s.Task(f.ctx, scope, req.taskID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Mandate == nil || task.Mandate.OriginMessageID != reportID {
			t.Fatalf("worker task %s did not originate from queued report %s", req.taskID, reportID)
		}
		t.Logf("worker %s completed chat %s before investigation task %s for report %s", worker.ID, chat.Message.ID, req.taskID, reportID)
		if !strings.Contains(req.prompt, tailEvidence) {
			t.Fatalf("queued investigation task %s omitted tail evidence from report %s beyond the 240-character excerpt and 50-message history window", req.taskID, reportID)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("queued read-only investigation did not start after capacity released")
	}
}
