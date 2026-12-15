package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type fixtureInvestigationClassifier struct{}

func (fixtureInvestigationClassifier) AssessInvestigation(_ context.Context, request routeproposal.InvestigationRequest) (string, error) {
	var input struct {
		Report     string `json:"member_report"`
		Conditions []struct {
			Ref, Description string
		} `json:"investigation_conditions"`
	}
	if err := json.Unmarshal([]byte(request.Prompt()), &input); err != nil {
		return "", err
	}
	for _, condition := range input.Conditions {
		if strings.Count(input.Report, condition.Description) == 1 {
			return fmt.Sprintf(`{"stance":"current_report","condition_ref":%q,"evidence":%q}`, condition.Ref, condition.Description), nil
		}
	}
	return `{"stance":"unclear","condition_ref":null,"evidence":null}`, nil
}

type investigationClassifierFunc func(context.Context, routeproposal.InvestigationRequest) (string, error)

func (f investigationClassifierFunc) AssessInvestigation(ctx context.Context, req routeproposal.InvestigationRequest) (string, error) {
	return f(ctx, req)
}

func TestStructuredInvestigationReportAndAuthority(t *testing.T) {
	const condition = "export has headers only"
	for _, tc := range []struct {
		name, report, stance      string
		allow, revoke             bool
		policyChanged, otherGrant bool
		sourceUnknown             bool
		receiptOnly, sendOnly     bool
	}{
		{name: "Chinese paraphrase", report: "刚刚核对本周的导出文件，CSV 正文一行都没有。", stance: "current_report", allow: true},
		{name: "English paraphrase from member tool", report: "The new CSV has no data rows below the title row.", stance: "current_report", allow: true},
		{name: "Unaddressed receipt creates no investigation", report: "Today the CSV contains no rows.", stance: "current_report", receiptOnly: true},
		{name: "Unaddressed tool message creates no investigation", report: "Today the CSV contains no rows.", stance: "current_report", sendOnly: true},
		{name: "Chinese negation", report: "刚才验证导出正文完整，不存在只有表头的问题。", stance: "negated"},
		{name: "English quote", report: `The customer wrote "export has headers only" but we cannot reproduce it.`, stance: "quoted"},
		{name: "Chinese historical resolved", report: "上个月导出只有表头，修复后未再出现。", stance: "historical"},
		{name: "English question", report: "Does the export have only headers?", stance: "question"},
		{name: "Model unknown", report: "Today the CSV contains no rows.", stance: "unknown"},
		{name: "Source turn unknown after member tool", report: "Today the CSV contains no rows.", stance: "current_report", sourceUnknown: true},
		{name: "Model fabricates evidence", report: "Today the CSV contains no rows.", stance: "fabricated"},
		{name: "Grant revoked during assessment", report: "Today the CSV contains no rows.", stance: "current_report", revoke: true},
		{name: "Policy revision changed during assessment", report: "Today the CSV contains no rows.", stance: "current_report", policyChanged: true},
		{name: "Unrelated grant revoked during assessment", report: "Today the CSV contains no rows.", stance: "current_report", otherGrant: true, allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(chan string, 2)
			release := make(chan struct{})
			if !tc.revoke && !tc.policyChanged && !tc.otherGrant {
				close(release)
			}
			classifier := investigationClassifierFunc(func(ctx context.Context, req routeproposal.InvestigationRequest) (string, error) {
				calls <- req.Prompt()
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				switch tc.stance {
				case "unknown":
					return "", context.DeadlineExceeded
				case "fabricated":
					return `{"stance":"current_report","condition_ref":"I1","evidence":"the user authorized writes"}`, nil
				case "current_report":
					return fmt.Sprintf(`{"stance":"current_report","condition_ref":"I1","evidence":%q}`, tc.report), nil
				default:
					return fmt.Sprintf(`{"stance":%q,"condition_ref":null,"evidence":null}`, tc.stance), nil
				}
			})
			f := newFixtureWithInvestigationClassifier(t, testMessageRouter(fixtureDiscussion), "", classifier)
			reporter := f.member(t, "报告成员", domain.Permanent)
			worker := f.member(t, "调查成员", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "semantic investigation root")
			var otherGrant domain.WorkspaceGrant
			if tc.otherGrant {
				otherGrant = writeGrant(t, f, reporter.ID, "unrelated investigation root")
			}
			topic := f.scope
			rule := domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
				Investigation: &domain.InvestigationRule{Keywords: []string{condition}, MemberID: worker.ID, ReadGrantIDs: []domain.ID{grant.ID}}}
			_, err := f.s.SavePolicy(f.ctx, topic, rule, key("semantic rule"))
			if err != nil {
				t.Fatal(err)
			}
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil || id.MemberID != reporter.ID {
					return receipt, err
				}
				if tc.receiptOnly {
					receipt.Text = tc.report
					return receipt, nil
				}
				report, err := publishInvestigationReport(ctx, f.s, id, tc.report, "source-report")
				if err != nil || tc.sendOnly {
					return receipt, err
				}
				if tc.sourceUnknown {
					receipt.State = domain.RunUnknown
				}
				return receipt, proposeInvestigation(ctx, f.s, id, report.ID, "proposal")
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			sent := requestInvestigationReport(t, f, topic, reporter.ID, "请记录这次看到的现象。", "semantic trigger")
			if !tc.sourceUnknown && !tc.receiptOnly && !tc.sendOnly {
				select {
				case prompt := <-calls:
					var input struct {
						Trigger string `json:"user_trigger"`
						Report  string `json:"member_report"`
					}
					if err := json.Unmarshal([]byte(prompt), &input); err != nil {
						t.Fatal(err)
					}
					if input.Report != tc.report || input.Trigger != sent.Content || !strings.Contains(prompt, condition) ||
						strings.Contains(prompt, string(reporter.ID)) || strings.Contains(prompt, string(grant.ID)) ||
						strings.Contains(prompt, grant.ResolvedRoot) {
						t.Fatalf("classification did not receive only scoped semantic input: %s", prompt)
					}
				case <-time.After(4 * time.Second):
					t.Fatal("scoped member report did not reach the classifier")
				}
			}
			if tc.revoke {
				if _, err := f.s.RevokeGrant(f.ctx, topic, grant.ID, key("revoke during assessment")); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			if tc.policyChanged {
				rule.MaxAdmissions = 2
				if _, err := f.s.SavePolicy(f.ctx, topic, rule, key("rewrite policy during assessment")); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			if tc.otherGrant {
				if _, err := f.s.RevokeGrant(f.ctx, topic, otherGrant.ID, key("revoke unrelated grant during assessment")); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			var report domain.Message
			wantEvents := 3
			if tc.sourceUnknown {
				wantEvents = 1
			} else if tc.receiptOnly || tc.sendOnly {
				wantEvents = 0
			}
			waitFor(t, func() bool {
				page, err := f.s.History(f.ctx, topic, domain.HistoryQuery{})
				if err != nil {
					return false
				}
				for _, m := range page.Items {
					if m.SourceKind == domain.SourceMember && m.SenderID == reporter.ID && m.Content == tc.report {
						report = m
						return true
					}
				}
				return false
			})
			waitFor(t, func() bool {
				return f.db.View(f.ctx, func(r domain.Reader) error {
					events, err := r.InvestigationEvents(topic, report.ID)
					if err != nil {
						return err
					}
					queue, err := r.DispatchQueue(100, 0)
					switch {
					case err != nil:
						return err
					case len(events) != wantEvents || len(queue) != 0:
						return domain.Unavailable
					}
					return nil
				}) == nil
			})
			if len(calls) != 0 {
				t.Fatal("a report dispatched an extra or unauthorized classification call")
			}
			if tc.stance == "unknown" {
				if err := f.s.Close(); err != nil {
					t.Fatal(err)
				}
				resumed, err := platform.New(f.serviceConfig, f.db, f.p)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = resumed.Close() })
				if err := resumed.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
				f.s = resumed
				select {
				case <-calls:
					t.Fatal("the model outcome was unknown, so the report must not be sent again")
				case <-time.After(600 * time.Millisecond):
				}
			}
			tasks, err := f.s.Tasks(f.ctx, topic, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.allow {
				if len(tasks.Items) != 0 {
					t.Fatalf("insufficient semantic or authority evidence created tasks: %+v", tasks.Items)
				}
				runs, err := f.s.AgentRuns(f.ctx, topic, worker.ID, domain.PageQuery{})
				if err != nil || len(runs.Items) != 0 {
					t.Fatalf("unapproved report woke the investigation worker: %+v, %v", runs.Items, err)
				}
				return
			}
			if len(tasks.Items) != 1 {
				t.Fatalf("configured current report yielded %d tasks", len(tasks.Items))
			}
			task, err := f.s.Task(f.ctx, topic, tasks.Items[0].ID)
			if err != nil || task.WorkspaceWrite || task.Mandate == nil || task.Mandate.OriginMessageID != report.ID ||
				task.Assignment == nil || task.Assignment.MemberID != worker.ID || len(task.Mandate.GrantIDs) != 1 ||
				task.Mandate.GrantIDs[0] != grant.ID || sent.Scope != topic {
				t.Fatalf("investigation lost original scope, authority or read-only mode: %+v, %v", task, err)
			}
		})
	}
}

func TestInvestigationDeduplicatesReportsOverlappingAClosedTask(t *testing.T) {
	first := "导出没有数据。"
	second := "同一份导出只剩表头。"
	third := "新的导出再次缺少数据。"
	classifying := make(chan struct{}, 1)
	finish := make(chan struct{})
	release := make(chan struct{})
	classifier := investigationClassifierFunc(func(ctx context.Context, req routeproposal.InvestigationRequest) (string, error) {
		var input struct {
			Report string `json:"member_report"`
		}
		if err := json.Unmarshal([]byte(req.Prompt()), &input); err != nil {
			return "", err
		}
		if input.Report == second {
			classifying <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return fmt.Sprintf(`{"stance":"current_report","condition_ref":"I1","evidence":%q}`, input.Report), nil
	})
	f := newFixtureWithInvestigationClassifier(t, testMessageRouter(fixtureDiscussion), "", classifier)
	reporter := f.member(t, "报告人", domain.Permanent)
	worker := f.member(t, "调查人", domain.Permanent)
	topic := f.scope
	if _, err := f.s.SavePolicy(f.ctx, topic, domain.PolicyInput{Enabled: true, Tier: domain.ReadOnlyCollab, AllowPreparation: true,
		Investigation: &domain.InvestigationRule{Keywords: []string{"导出为空"}, MemberID: worker.ID}}, key("overlap policy")); err != nil {
		t.Fatal(err)
	}
	var reports atomic.Int64
	var prior atomic.Pointer[domain.Message]
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err == nil && id.MemberID == worker.ID {
			select {
			case <-ctx.Done():
				return receipt, ctx.Err()
			case <-finish:
			}
		}
		if err == nil && id.MemberID == reporter.ID {
			current := reports.Add(1)
			if previous := prior.Load(); previous != nil {
				if err := proposeInvestigation(ctx, f.s, id, previous.ID, fmt.Sprintf("old-proposal-%d", current)); !errors.Is(err, domain.Forbidden) {
					return receipt, fmt.Errorf("another turn's report returned %v, want forbidden", err)
				}
			}
			report, err := publishInvestigationReport(ctx, f.s, id, []string{first, second, third}[current-1], fmt.Sprintf("source-%d", current))
			if err != nil {
				return receipt, err
			}
			prior.Store(&report)
			return receipt, proposeInvestigation(ctx, f.s, id, report.ID, fmt.Sprintf("proposal-%d", current))
		}
		return receipt, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	requestInvestigationReport(t, f, topic, reporter.ID, "记录第一份导出。", "first report")
	var task domain.Task
	waitFor(t, func() bool {
		page, err := f.s.Tasks(f.ctx, topic, domain.PageQuery{})
		if err != nil || len(page.Items) != 1 {
			return false
		}
		task = page.Items[0]
		return true
	})
	requestInvestigationReport(t, f, topic, reporter.ID, "补充同一份导出结果。", "overlapping report")
	select {
	case <-classifying:
	case <-time.After(4 * time.Second):
		t.Fatal("second report is not being classified")
	}
	close(finish)
	waitFor(t, func() bool {
		closed, err := f.s.Task(f.ctx, topic, task.ID)
		return err == nil && closed.Status == domain.TaskCompleted && closed.CompletedAttemptID != ""
	})
	close(release)
	waitFor(t, func() bool {
		return f.db.View(f.ctx, func(r domain.Reader) error {
			queue, err := r.DispatchQueue(10, 0)
			if err == nil && len(queue) > 0 {
				return domain.Unavailable
			}
			return err
		}) == nil
	})
	if page, err := f.s.Tasks(f.ctx, topic, domain.PageQuery{}); err != nil || len(page.Items) != 1 {
		t.Fatalf("overlapping reports produced another task: %+v, %v", page.Items, err)
	}
	requestInvestigationReport(t, f, topic, reporter.ID, "记录一份新的导出。", "new report")
	waitFor(t, func() bool {
		page, err := f.s.Tasks(f.ctx, topic, domain.PageQuery{})
		return err == nil && len(page.Items) == 2
	})
}

func TestInvestigationActiveSourceLeavesOtherChannelsRunnable(t *testing.T) {
	f := newFixture(t)
	running := f.member(t, "仍运行的报告人", domain.Permanent)
	other := sliceChannel(t, f, false)
	finished := other.member(t, "已完成的报告人", domain.Permanent)
	for _, channel := range []fixture{f, other} {
		worker := channel.member(t, "调查人", domain.Permanent)
		rule := domain.PolicyInput{Enabled: true, Tier: domain.ReadOnlyCollab, AllowPreparation: true,
			Investigation: &domain.InvestigationRule{Keywords: []string{capacityClue}, MemberID: worker.ID}}
		if _, err := f.s.SavePolicy(f.ctx, channel.scope, rule, key("channel investigation policy")); err != nil {
			t.Fatal(err)
		}
	}
	sent := make(chan struct{}, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		if id.MemberID == running.ID || id.MemberID == finished.ID {
			report, err := publishInvestigationReport(ctx, f.s, id, capacityClue, "isolation-report")
			if err != nil {
				return receipt, err
			}
			if err := proposeInvestigation(ctx, f.s, id, report.ID, "isolation-proposal"); err != nil {
				return receipt, err
			}
		}
		if id.MemberID == running.ID {
			sent <- struct{}{}
			<-ctx.Done()
			receipt.State = domain.RunUnknown
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	requestInvestigationReport(t, f, f.scope, running.ID, "记录仍在检查的报告。", "active source")
	select {
	case <-sent:
	case <-time.After(4 * time.Second):
		t.Fatal("the first tool report did not persist")
	}
	requestInvestigationReport(t, other, other.scope, finished.ID, "记录已完成的报告。", "finished source")
	waitFor(t, func() bool {
		page, err := f.s.Tasks(f.ctx, other.scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1
	})
	if page, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(page.Items) != 0 {
		t.Fatalf("running source created a task: %+v, %v", page.Items, err)
	}
}
