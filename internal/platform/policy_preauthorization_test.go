package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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
					Description: "核对父任务的交付内容", Requirement: "列出可复核的检查项"}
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
			var childIdentity domain.ExecutionIdentity
			select {
			case childIdentity = <-childRun:
				if childIdentity.TaskID != r.child.ID || childIdentity.MemberID != worker.ID || childIdentity.Scope != scope {
					t.Fatal("the scheduled child lost its task or scope binding")
				}
			case <-time.After(4 * time.Second):
				t.Fatal("authorized child did not reach the offline provider")
			}
			if change == "none" {
				return
			}
			waitFor(t, func() bool {
				run, err := f.s.AgentRun(f.ctx, childIdentity.TurnID)
				return err == nil && run.State == domain.RunSucceeded
			})
			switch change {
			case "constraint":
				_, err = f.s.AddWorkInput(f.ctx, scope, parent.ID, domain.WorkInput{Content: "只使用当日样本", Constraint: "只使用当日样本", DirectoryLimit: domain.WorkDirectoryUnchanged}, key("new parent constraint"))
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
