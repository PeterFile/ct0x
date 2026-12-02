package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestPreauthorizedSplitPinsParentAndRemainsBoundToAuthority(t *testing.T) {
	for _, change := range []string{"none", "constraint", "cancel", "policy"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			worker := f.member(t, "父任务负责人", domain.Permanent)
			p, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
				AllowPreparation: true, MaxAdmissions: 2}, key("split policy"))
			if err != nil {
				t.Fatal(err)
			}
			parent, grant := f.authorizeWrite(t, worker, t.TempDir())
			_ = writeGrant(t, f, worker.ID, "added after parent admission")
			parentDetails, err := f.s.Task(f.ctx, f.scope, parent.ID)
			if err != nil || parentDetails.Mandate == nil {
				t.Fatalf("parent details: %v", err)
			}
			type splitResult struct {
				child domain.Task
				err   error
			}
			results := make(chan splitResult, 1)
			childRun := make(chan domain.ExecutionIdentity, 1)
			release := make(chan struct{})
			defer close(release)
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil {
					return receipt, err
				}
				if id.TaskID != parent.ID {
					childRun <- id
					return receipt, nil
				}
				input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split"}, Title: "准备复核草稿",
					Description: "核对父任务的交付内容", Acceptance: "列出可复核的检查项"}
				call := domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: key("split").PayloadSHA256}
				check := func() (domain.Task, error) {
					forged := id
					forged.TaskID = "unrelated-task"
					if _, err := f.s.CallMemberTool(ctx, forged, call); !errors.Is(err, domain.Invalid) {
						return domain.Task{}, errors.New("forged parent identity was accepted")
					}
					value, err := f.s.CallMemberTool(ctx, id, call)
					if err != nil {
						return domain.Task{}, err
					}
					child := value.(domain.Task)
					replay, err := f.s.CallMemberTool(ctx, id, call)
					if err != nil || replay.(domain.Task).ID != child.ID {
						return child, errors.New("split retry changed the task")
					}
					input.IdempotencyKey = "split beyond budget"
					call.Input, call.PayloadSHA256 = input, key(input.IdempotencyKey).PayloadSHA256
					if _, err := f.s.CallMemberTool(ctx, id, call); !errors.Is(err, domain.Conflict) {
						return child, errors.New("split exceeded the admission limit")
					}
					return child, nil
				}
				child, err := check()
				results <- splitResult{child, err}
				if change != "none" {
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return receipt, nil
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			var r splitResult
			select {
			case r = <-results:
			case <-time.After(4 * time.Second):
				t.Fatal("parent did not reach the offline provider")
			}
			if r.err != nil {
				t.Fatalf("authorized prepare-task split: %v", r.err)
			}
			scope := f.scope
			scope.ThreadID = parent.ThreadID
			detail, err := f.s.Task(f.ctx, scope, r.child.ID)
			if err != nil || detail.Mandate == nil || detail.Assignment == nil || detail.WorkspaceWrite ||
				detail.Mandate.AuthorityKind != domain.PolicyAuthority || detail.Mandate.PolicyRevision != p.Revision ||
				detail.Assignment.MemberID != worker.ID || !slices.Equal(detail.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("split did not preserve the policy, owner, and prior grant bounds: %v", err)
			}
			raw, err := json.Marshal(detail.Mandate)
			if err != nil {
				t.Fatal(err)
			}
			var provenance struct {
				ParentTaskID    domain.ID `json:"parent_task_id"`
				ParentMandateID domain.ID `json:"parent_mandate_id"`
			}
			if err := json.Unmarshal(raw, &provenance); err != nil || provenance.ParentTaskID != parent.ID ||
				provenance.ParentMandateID != parentDetails.Mandate.ID {
				t.Fatalf("split did not expose its parent task and mandate: %v", err)
			}
			switch change {
			case "none":
				select {
				case id := <-childRun:
					if id.TaskID != r.child.ID || id.MemberID != worker.ID || id.Scope != scope {
						t.Fatal("the scheduled child lost its task or scope binding")
					}
					return
				case <-time.After(4 * time.Second):
					t.Fatal("authorized child did not reach the offline provider")
				}
			case "constraint":
				_, err = f.s.AddWorkInput(f.ctx, scope, parent.ID, domain.WorkInput{Content: "只使用当日样本", Constraint: "只使用当日样本"}, key("new parent constraint"))
			case "cancel":
				_, err = f.s.CancelTask(f.ctx, scope, parent.ID, "停止父任务", key("revoke parent"))
			case "policy":
				_, err = f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab}, key("disable split"))
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.s.StartAttempt(f.ctx, scope, r.child.ID, domain.AttemptInput{}, key("stale child start"))
			if !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("stale child under %s could reserve an attempt: %v", change, err)
			}
		})
	}
}

func TestInvestigationRuleUsesOnlyTrustedScopedClue(t *testing.T) {
	for _, mode := range []string{"member tool", "provider receipt"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			reporter := f.member(t, "报告成员", domain.Permanent)
			worker := f.member(t, "调查成员", domain.Permanent)
			grant := writeGrant(t, f, worker.ID, "investigation grant")
			_ = writeGrant(t, f, worker.ID, "unrelated directory")
			const clue = "导出偶尔只有表头"
			origin := f.message(t, domain.MessageInput{Content: "新话题：导出", Routing: domain.RoutePublic}, key("topic"))
			path := "/policy?thread_id=" + string(origin.Message.ThreadID)
			body := fmt.Sprintf(`{"tier":"read_only_collab","enabled":true,"allow_preparation":true,"investigation":{"keywords":[%q],"member_id":%q,"read_grant_ids":[%q]}}`,
				clue, worker.ID, grant.ID)
			w := policyRequest(t, f, http.MethodPut, path, body)
			if w.Code != http.StatusOK {
				t.Fatalf("saving scoped investigation policy returned %d, want 200", w.Code)
			}
			p, err := f.s.Policy(f.ctx, origin.Message.Scope)
			if err != nil {
				t.Fatal(err)
			}
			w = policyRequest(t, f, http.MethodGet, path, "")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"investigation":`) {
				t.Fatalf("investigation policy did not round trip: %d", w.Code)
			}
			bad := strings.Replace(body, string(grant.ID), "not-in-this-channel", 1)
			w = policyRequest(t, f, http.MethodPut, path, bad)
			if w.Code != http.StatusNotFound {
				t.Fatalf("foreign grant in investigation rule returned %d, want 404", w.Code)
			}
			public := f.message(t, domain.MessageInput{ThreadID: origin.Message.ThreadID, Content: clue, Routing: domain.RoutePublic}, key("user only public"))
			if public.Task != nil || len(public.Deliveries) != 0 {
				t.Fatal("public message triggered a policy task or a wakeup")
			}
			other := f.message(t, domain.MessageInput{Content: "新话题：独立讨论", Routing: domain.RoutePublic}, key("unrelated topic"))
			fromTool := make(chan error, 2)
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return receipt, err
				}
				id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
				if err != nil || id.MemberID != reporter.ID {
					return receipt, err
				}
				if mode == "provider receipt" {
					receipt.Text = clue
					return receipt, nil
				}
				for _, messageKey := range []string{"report", "report", "repeat clue"} {
					in := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: messageKey}, Content: clue}
					_, err = f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolSendMessage,
						Input: in, PayloadSHA256: key(messageKey).PayloadSHA256})
					if err != nil {
						break
					}
				}
				fromTool <- err
				return receipt, err
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			for _, thread := range []domain.MessageResult{other, origin} {
				request := f.message(t, domain.MessageInput{ThreadID: thread.Message.ThreadID, Content: "请在此记录发现的现象。",
					RecipientMemberIDs: []domain.ID{reporter.ID}, Routing: domain.RouteDirect}, key(thread.Message.Content))
				if request.Task != nil || request.Decision != nil {
					t.Fatal("discussion setup opened a task")
				}
				if mode == "member tool" {
					select {
					case err := <-fromTool:
						if err != nil {
							t.Fatal(err)
						}
					case <-time.After(4 * time.Second):
						t.Fatal("member did not report a clue")
					}
				}
				waitFor(t, func() bool {
					page, err := f.s.History(f.ctx, thread.Message.Scope, domain.HistoryQuery{Text: clue})
					return err == nil && slices.ContainsFunc(page.Items, func(m domain.Message) bool { return m.SenderID == reporter.ID })
				})
			}
			page, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(page.Items) != 1 || page.Items[0].ThreadID != origin.Message.ThreadID {
				t.Fatalf("rule created %d tasks across its scope and control scope, want 1: %v", len(page.Items), err)
			}
			task, err := f.s.Task(f.ctx, origin.Message.Scope, page.Items[0].ID)
			if err != nil || task.WorkspaceWrite || task.Mandate == nil || task.Assignment == nil || task.Assignment.MemberID != worker.ID ||
				task.Mandate.AuthorityKind != domain.PolicyAuthority || task.Mandate.PolicyRevision != p.Revision ||
				!slices.Equal(task.Mandate.GrantIDs, []domain.ID{grant.ID}) {
				t.Fatalf("investigation lost its rule, assignee, or read-only scope: %v", err)
			}
			history, err := f.s.History(f.ctx, origin.Message.Scope, domain.HistoryQuery{MessageID: task.Mandate.OriginMessageID})
			if err != nil || len(history.Items) != 1 || history.Items[0].SourceKind != domain.SourceMember ||
				history.Items[0].SenderID != reporter.ID || history.Items[0].Content != clue {
				t.Fatalf("investigation did not reference the reporting member's message: %v", err)
			}
			inbox, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{})
			if err != nil || len(inbox.Items) != 0 {
				t.Fatalf("rule-generated investigation required manual approval: %v", err)
			}
		})
	}
}
