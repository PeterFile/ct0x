package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTerminalOwnerRejectsNewRESTDelegation(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunAborted, domain.RunAbortedAfterCrash, domain.RunFailedReconciled} {
		t.Run(string(state), func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			path := f.path() + "/delegations?thread_id=" + string(owner.identity.ThreadID)
			firstBody := fmt.Sprintf(`{"delegate_member_id":%q,"question":"核查首批样本"}`, f.child.ID)
			first := response[domain.WorkDelegation](t, f.request("POST", path, firstBody, "first", ""), http.StatusCreated)
			child := f.next(t)
			close(child.release)
			waitProviderRun(t, f.fixture, f.child.ID, domain.RunSucceeded)

			attemptPath := fmt.Sprintf("/api/v1/projects/%s/attempts/%s", f.scope.ProjectID, owner.identity.AttemptID)
			if state == domain.RunAborted || state == domain.RunAbortedAfterCrash {
				response[domain.Attempt](t, f.request("POST", attemptPath+"/cancel", "", "cancel", ""), http.StatusAccepted)
			}
			if state == domain.RunAborted {
				owner.outcome <- domain.RunAborted
			} else {
				owner.outcome <- domain.RunUnknown
				waitProviderRun(t, f.fixture, f.owner.ID, domain.RunUnknown)
				f.p.inspect.Store(domain.ProcessAbsent)
				body, err := json.Marshal(domain.ReconcileInput{Mode: domain.ReconcileNoWriteOps, Process: process})
				if err != nil {
					t.Fatal(err)
				}
				result := response[domain.ReconcileResult](t, f.request("POST", attemptPath+"/reconcile", string(body), "reconcile", ""), http.StatusOK)
				if result.Attempt.State != state {
					t.Fatalf("reconciliation state = %s, want %s", result.Attempt.State, state)
				}
			}
			waitProviderRun(t, f.fixture, f.owner.ID, state)
			detail := response[domain.TaskDetails](t, f.request("GET", f.path(), "", "", ""), http.StatusOK)
			if detail.Status != domain.TaskOpen || detail.ActiveAttemptID != owner.identity.AttemptID {
				t.Fatalf("expected an open task with its original current attempt, got %s with attempt %q", detail.Status, detail.ActiveAttemptID)
			}
			if replay := response[domain.WorkDelegation](t, f.request("POST", path, firstBody, "first", ""), http.StatusCreated); replay.ID != first.ID {
				t.Errorf("delegation replay ID = %q, want %q", replay.ID, first.ID)
			}

			const question = "核查终止后的样本"
			body := fmt.Sprintf(`{"delegate_member_id":%q,"question":%q}`, f.child.ID, question)
			response[any](t, f.request("POST", path, body, "first", ""), http.StatusConflict)
			assertTerminalRESTDelegation(t, f, path, body)
			assertRejectedDelegationEffects(t, f, owner.identity.Scope, question, first.ID)
			if t.Failed() {
				return
			}

			handback := response[domain.WorkReport](t, f.request("POST", f.path()+"/handbacks?thread_id="+string(owner.identity.ThreadID),
				`{"report":"请协调员处理已完成的核对"}`, "handback", ""), http.StatusCreated)
			coordinator := f.next(t)
			close(coordinator.release)
			if coordinator.identity.MemberID != f.coordinator.ID {
				t.Fatalf("handback recipient = %q, want %q", coordinator.identity.MemberID, f.coordinator.ID)
			}
			reports := response[domain.Page[domain.WorkReport]](t, f.request("GET", f.path()+"/reports", "", "", ""), http.StatusOK)
			if len(reports.Items) != 1 || reports.Items[0].ID != handback.ID {
				t.Fatalf("handback report missing: %+v", reports.Items)
			}

			next := response[domain.Attempt](t, f.request("POST", f.path()+"/attempts", "{}", "restart", ""), http.StatusCreated)
			newOwner := f.next(t)
			close(newOwner.release)
			waitProviderRun(t, f.fixture, f.owner.ID, domain.RunSucceeded)
			after := response[domain.WorkDelegation](t, f.request("POST", path, body, "new", ""), http.StatusCreated)
			if next.ID == owner.identity.AttemptID || after.AuthorAttemptID != next.ID || after.AuthorTurnID != newOwner.identity.TurnID {
				t.Fatalf("new delegation did not bind to the new successful attempt: %+v", after)
			}
			worker := f.next(t)
			close(worker.release)
			if worker.identity.MemberID != f.child.ID || worker.identity.TaskID != f.task.ID {
				t.Fatalf("new delegation did not launch for the intended recipient and task")
			}
		})
	}
}

func TestTerminalAuthorTurnRejectsNewRESTDelegation(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	owner.outcome <- domain.RunAborted
	waitProviderRun(t, f.fixture, f.owner.ID, domain.RunAborted)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		current, err := tx.Attempt(f.scope.ProjectID, owner.identity.AttemptID)
		if err != nil {
			return err
		}
		task, err := tx.Task(f.scope, f.task.ID)
		if err != nil {
			return err
		}
		current.ID, current.State, current.ActorID = "attempt-with-aborted-turn", domain.RunSucceeded, domain.LocalUser
		current.CreatedAt, current.UpdatedAt = time.Now().UTC(), time.Now().UTC()
		if err := tx.SaveAttempt(current); err != nil {
			return err
		}
		task.ActiveAttemptID = current.ID
		return tx.SaveTask(task.Task)
	}); err != nil {
		t.Fatal(err)
	}
	const question = "核查终止轮次后的样本"
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":%q}`, f.child.ID, question)
	assertTerminalRESTDelegation(t, f, f.path()+"/delegations", body)
	assertRejectedDelegationEffects(t, f, owner.identity.Scope, question)
}

func TestTerminalAuthorAttemptRejectsNewMCPDelegation(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer func() { owner.outcome <- domain.RunAborted }()
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		attempt, err := tx.Attempt(f.scope.ProjectID, owner.identity.AttemptID)
		if err != nil {
			return err
		}
		attempt.State, attempt.UpdatedAt = domain.RunAborted, time.Now().UTC()
		return tx.SaveAttempt(attempt)
	}); err != nil {
		t.Fatal(err)
	}
	const question = "核查终止尝试后的样本"
	args := fmt.Sprintf(`{"idempotency_key":"ended","task_id":%q,"delegate_member_id":%q,"question":%q}`, f.task.ID, f.child.ID, question)
	rpc := response[libraryRPCResult](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", args), http.StatusOK)
	if !rpc.Result.IsError {
		t.Errorf("MCP delegate_work isError=false, want precondition_failed for the terminal attempt")
	} else if problem := libraryToolPayload[domain.Problem](t, rpc, true); problem.Code != domain.PreconditionFailed {
		t.Errorf("MCP delegate_work returned %s, want %s", problem.Code, domain.PreconditionFailed)
	}
	assertRejectedDelegationEffects(t, f, owner.identity.Scope, question)
}

func assertTerminalRESTDelegation(t *testing.T, f collaborationFixture, path, body string) {
	t.Helper()
	w := f.request("POST", path, body, "new", "")
	if w.Code != http.StatusPreconditionFailed {
		t.Errorf("POST /delegations returned HTTP %d, want 412 precondition_failed", w.Code)
		return
	}
	problem := response[struct{ Error domain.Problem }](t, w, http.StatusPreconditionFailed).Error
	if problem.Code != domain.PreconditionFailed {
		t.Errorf("POST /delegations returned %s, want %s", problem.Code, domain.PreconditionFailed)
	}
}

func assertRejectedDelegationEffects(t *testing.T, f collaborationFixture, scope domain.Scope, question string, priorIDs ...domain.ID) {
	t.Helper()
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request("GET", f.path()+"/delegations", "", "", ""), http.StatusOK)
	if len(delegations.Items) != len(priorIDs) {
		t.Errorf("delegation count = %d, want %d", len(delegations.Items), len(priorIDs))
	} else {
		for i, d := range delegations.Items {
			if d.ID != priorIDs[i] {
				t.Errorf("delegation %d = %q, want %q", i, d.ID, priorIDs[i])
			}
		}
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		history, err := r.History(scope, domain.HistoryQuery{Text: question})
		if err != nil {
			return err
		}
		if len(history.Items) != 0 {
			t.Errorf("rejected delegation persisted %d notices", len(history.Items))
		}
		queued, err := r.WakeupQueue(100, domain.Wakeup{})
		if err != nil {
			return err
		}
		for _, wake := range queued {
			if wake.TaskID == f.task.ID && wake.MemberID == f.child.ID {
				t.Error("rejected delegation left a queued wakeup")
			}
		}
		runs, err := r.AgentRuns(scope, f.child.ID, domain.PageQuery{})
		if len(runs.Items) != len(priorIDs) {
			t.Errorf("delegated run count = %d, want %d", len(runs.Items), len(priorIDs))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
