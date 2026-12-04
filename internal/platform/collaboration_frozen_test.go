package platform_test

import (
	"context"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestDelegationBlockedWhileOwnerAttemptIsFrozen(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunUnknown, domain.RunCancelRequested} {
		t.Run(string(state), func(t *testing.T) {
			f := collaborationSetup(t, false)
			path := f.path()
			ownerRun := f.next(t)
			defer close(ownerRun.release)

			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				turn, err := tx.Turn(ownerRun.identity.TurnID)
				if err != nil {
					return err
				}
				attempt, err := tx.Attempt(f.scope.ProjectID, ownerRun.identity.AttemptID)
				if err != nil {
					return err
				}
				at := time.Now().UTC()
				turn.State, turn.UpdatedAt = state, at
				attempt.State, attempt.UpdatedAt = state, at
				if state == domain.RunCancelRequested {
					turn.CancelRequestedAt, attempt.CancelRequestedAt = &at, &at
				}
				if err := tx.UpdateTurn(turn, turn.ClaimToken); err != nil {
					return err
				}
				return tx.SaveAttempt(attempt)
			}); err != nil {
				t.Fatal(err)
			}

			body := `{"delegate_member_id":"` + string(f.child.ID) + `","question":"在冻结状态下尝试新委派"}`
			reply := f.request("POST", path+"/delegations?thread_id="+string(ownerRun.identity.ThreadID), body, "frozen-delegate", "")
			if reply.Code != http.StatusConflict {
				t.Fatalf("POST /delegations while owner=%s returned %d: %s", state, reply.Code, reply.Body.String())
			}
			handback := f.request("POST", path+"/handbacks?thread_id="+string(ownerRun.identity.ThreadID), `{"report":"在冻结状态下尝试回交"}`, "frozen-handback", "")
			if handback.Code != http.StatusConflict {
				t.Fatalf("POST /handbacks while owner=%s returned %d: %s", state, handback.Code, handback.Body.String())
			}
		})
	}
}

func TestSchedulerDoesNotLaunchDelegationWhileOwnerIsFrozen(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunUnknown, domain.RunCancelRequested} {
		t.Run(string(state), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			db, err := store.Open(filepath.Join(dir, "workspace.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			p := &testProvider{runs: make(chan domain.RunRequest, 16)}
			running := make(chan taskRun, 8)
			next := func(phase string) taskRun {
				t.Helper()
				select {
				case run := <-running:
					return run
				case <-time.After(4 * time.Second):
					t.Fatalf("no run for %s", phase)
					return taskRun{}
				}
			}
			var ownerUnknown atomic.Bool
			var ownerTurnID atomic.Value
			p.run = func(runCtx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native-" + string(req.SessionID)}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				run := taskRun{request: req, release: make(chan struct{})}
				running <- run
				select {
				case <-run.release:
				case <-runCtx.Done():
				}
				finalState := domain.RunSucceeded
				if ownerUnknown.Load() && ownerTurnID.Load() == req.MCPToken {
					finalState = domain.RunUnknown
				}
				return domain.ExecutionReceipt{State: finalState, Process: process, NativeSessionID: "native-" + string(req.SessionID), AcceptedAt: &at, FinishedAt: &at}, nil
			}
			s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data"), MaxActive: 2,
				MCPURL: "http://127.0.0.1:7310" + domain.MemberMCPPath}, db, p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			pr, err := s.CreateProject(ctx, domain.ProjectInput{Name: "冻结委派", RootPath: dir}, key("project"))
			if err != nil {
				t.Fatal(err)
			}
			ch, err := s.CreateChannel(ctx, pr.ID, domain.ChannelInput{Name: "群"}, key("channel"))
			if err != nil {
				t.Fatal(err)
			}
			scope := domain.Scope{ProjectID: pr.ID, ChannelID: ch.ID}
			owner, err := s.SaveMember(ctx, scope, "", domain.MemberInput{Name: "负责人", Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent}, key("owner"))
			if err != nil {
				t.Fatal(err)
			}
			child, err := s.SaveMember(ctx, scope, "", domain.MemberInput{Name: "协作者", Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent}, key("child"))
			if err != nil {
				t.Fatal(err)
			}
			blocker, err := s.SaveMember(ctx, scope, "", domain.MemberInput{Name: "占位成员", Role: "协作", ProviderID: "test", Lifecycle: domain.Permanent}, key("blocker"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.SavePolicy(ctx, scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, DiscussionBudget: 4}, key("policy")); err != nil {
				t.Fatal(err)
			}
			task, err := s.CreateTask(ctx, scope, domain.TaskInput{Title: "主任务", Acceptance: "完成核对", AssigneeMemberID: owner.ID}, key("task"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, s, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.Start(ctx); err != nil {
				t.Fatal(err)
			}
			discussion, err := s.SendMessage(ctx, scope, domain.MessageInput{ThreadID: task.ThreadID, Routing: domain.RouteDirect,
				RecipientMemberIDs: []domain.ID{owner.ID}, Content: "讨论后请求授权"}, key("discuss"))
			if err != nil || len(discussion.Deliveries) != 1 {
				t.Fatalf("send authorization discussion: %+v, %v", discussion, err)
			}
			discRun := next("authorization discussion")
			discID, err := s.AuthenticateMember(ctx, discRun.request.MCPToken)
			if err != nil {
				t.Fatal(err)
			}
			prop, err := s.CallMemberTool(ctx, discID, domain.MemberCall{Name: domain.ToolProposeTaskDecision,
				PayloadSHA256: key("ask").PayloadSHA256,
				Input:         domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, TaskID: task.ID, Question: "授权主任务"}})
			if err != nil {
				t.Fatal(err)
			}
			decision := prop.(domain.Decision)
			close(discRun.release)
			waitProviderRun(t, fixture{ctx: ctx, s: s, scope: scope}, owner.ID, domain.RunSucceeded)

			approve := 0
			if _, err := s.AnswerDecision(ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &approve}, key("approve")); err != nil {
				t.Fatal(err)
			}
			ownerRun := next("authorized owner attempt")
			ownerID, err := s.AuthenticateMember(ctx, ownerRun.request.MCPToken)
			if err != nil {
				t.Fatal(err)
			}
			ownerTurnID.Store(ownerRun.request.MCPToken)

			block, err := s.SendMessage(ctx, scope, domain.MessageInput{Routing: domain.RouteDirect,
				RecipientMemberIDs: []domain.ID{blocker.ID}, Content: "占用第二个并发槽位"}, key("block-slot"))
			if err != nil || len(block.Deliveries) != 1 {
				t.Fatalf("send second-slot blocker: %+v, %v", block, err)
			}
			blockerRun := next("second-slot blocker")

			delegated, err := s.DelegateWork(ctx, ownerID.Scope, task.ID, domain.DelegationInput{
				DelegateMemberID: child.ID, Question: "排队中的委派任务",
			}, key("queued-delegate"))
			if err != nil {
				t.Fatalf("queue delegation while slots full: %v", err)
			}

			if state == domain.RunUnknown {
				ownerUnknown.Store(true)
				close(ownerRun.release)
				waitProviderRun(t, fixture{ctx: ctx, s: s, scope: scope}, owner.ID, domain.RunUnknown)
			} else {
				if _, err := s.CancelAttempt(ctx, pr.ID, ownerID.AttemptID, key("cancel-owner")); err != nil {
					t.Fatal(err)
				}
				defer close(ownerRun.release)
			}
			close(blockerRun.release)

			select {
			case launched := <-running:
				close(launched.release)
				t.Fatalf("scheduler launched delegation %s while owner attempt was %s: session=%s", delegated.ID, state, launched.request.SessionID)
			case <-time.After(750 * time.Millisecond):
			}
			runs, err := s.AgentRuns(ctx, scope, child.ID, domain.PageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if len(runs.Items) != 0 {
				t.Fatalf("child member created %d turns while owner was %s", len(runs.Items), state)
			}
		})
	}
}
