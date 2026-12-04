package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type verificationReadback struct {
	domain.Verification
	ExecutionState domain.RunState `json:"execution_state"`
	VerdictID      domain.ID       `json:"verdict_id"`
}

func (f *verifierRuntimeFixture) restart(t *testing.T) {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	f.start(t)
}

func (f *verifierRuntimeFixture) verifications(t *testing.T) []verificationReadback {
	t.Helper()
	return response[domain.Page[verificationReadback]](t, f.request("GET", f.path()+"/verifications", "", "", ""), http.StatusOK).Items
}

func (f *verifierRuntimeFixture) checkRequest(t *testing.T, want domain.Verification, state domain.RunState, turn, attempt, verdict domain.ID) {
	t.Helper()
	for _, check := range f.verifications(t) {
		if check.ID != want.ID {
			continue
		}
		if check.RequestID != want.ID || check.SubmissionID != want.SubmissionID || check.VerifierID != want.VerifierID ||
			check.Outcome != domain.VerificationPending || check.Evidence != "" || check.ExecutionState != state ||
			check.TurnID != turn || check.AttemptID != attempt || check.VerdictID != verdict {
			t.Errorf("request %q read back with outcome %q, execution %q, turn %q, attempt %q, verdict %q, evidence %q; want pending outcome, execution %q, turn %q, attempt %q, verdict %q and no evidence",
				want.ID, check.Outcome, check.ExecutionState, check.TurnID, check.AttemptID, check.VerdictID, check.Evidence, state, turn, attempt, verdict)
		}
		return
	}
	t.Errorf("missing verification request %q", want.ID)
}

func (f *verifierRuntimeFixture) waitRunState(t *testing.T, id domain.ID, state domain.RunState) {
	t.Helper()
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return run.State == state
	})
}

func TestVerifierTerminalReceiptWithoutVerdict(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	f.reprobe(t, domain.AccountLoggedIn, true)
	first := response[domain.Verification](t, f.verificationRequest("first-verification"), http.StatusCreated)
	f.checkRequest(t, first, "", "", "", "")
	f.start(t)
	run, id := f.nextVerification(t)
	run.receipt <- domain.ExecutionReceipt{State: domain.RunFailed, Process: process, Reason: "验证轮次在登记结论前失败"}
	f.waitRunState(t, id.TurnID, domain.RunFailed)
	f.checkRequest(t, first, domain.RunFailed, id.TurnID, id.AttemptID, "")
	if got := f.verifications(t); len(got) != 1 {
		t.Errorf("provider failure fabricated a verdict: %+v", got)
	}

	f.restart(t)
	f.checkRequest(t, first, domain.RunFailed, id.TurnID, id.AttemptID, "")
	accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, f.submission.ID)
	response[any](t, f.request("POST", f.path()+"/reviews", accept, "accept-without-verdict", ""), http.StatusConflict)
	replay := response[domain.Verification](t, f.verificationRequest("first-verification"), http.StatusCreated)
	if replay.ID != first.ID || len(f.verifications(t)) != 1 {
		t.Fatalf("idempotent request replay scheduled a second verification: %+v", replay)
	}
	second := response[domain.Verification](t, f.verificationRequest("reschedule-verification"), http.StatusCreated)
	secondRun, secondID := f.nextVerification(t)
	if second.ID == first.ID || secondID.TurnID == id.TurnID || secondID.AttemptID == id.AttemptID {
		t.Fatalf("explicit reschedule reused the earlier request or execution: %+v %+v", second, secondID)
	}
	const args = `{"idempotency_key":"record-passing-verdict","outcome":"passed","evidence":"固定提交与验收要求一致"}`
	verdict := toolResponse[domain.Verification](t, f.tool(taskRun{request: secondRun.request}, verifierMCP, "record_verification", args))
	secondRun.receipt <- domain.ExecutionReceipt{State: domain.RunFailed, Process: process}
	f.waitRunState(t, secondID.TurnID, domain.RunFailed)
	f.checkRequest(t, first, domain.RunFailed, id.TurnID, id.AttemptID, "")
	f.checkRequest(t, second, domain.RunFailed, secondID.TurnID, secondID.AttemptID, verdict.ID)
	checks := f.verifications(t)
	if len(checks) != 3 || checks[0].ID != verdict.ID || checks[0].Outcome != domain.VerificationPassed ||
		checks[0].RequestID != second.ID || checks[0].Evidence != "固定提交与验收要求一致" {
		t.Fatalf("provider failure changed the recorded verdict: %+v", checks)
	}
	type runReadback struct {
		State        domain.RunState      `json:"state"`
		Verification *domain.Verification `json:"verification"`
	}
	const runPath = "/api/v1/me/agent-runs/"
	for _, suffix := range []string{"", "/activity?limit=1"} {
		run := response[runReadback](t, f.request("GET", runPath+string(secondID.TurnID)+suffix, "", "", ""), http.StatusOK)
		if suffix == "" && run.State != domain.RunFailed {
			t.Errorf("run detail state = %q, want failed", run.State)
		}
		check := run.Verification
		if check == nil || check.ID != verdict.ID || check.Outcome != domain.VerificationPassed || check.Evidence != "固定提交与验收要求一致" ||
			check.SubmissionID != f.submission.ID || check.TurnID != secondID.TurnID || check.RequestID != second.ID {
			t.Errorf("run %q%s has verification %+v, want its durable verdict %+v", secondID.TurnID, suffix, check, verdict)
		}
		previous := response[runReadback](t, f.request("GET", runPath+string(id.TurnID)+suffix, "", "", ""), http.StatusOK)
		if previous.Verification != nil {
			t.Errorf("run %q%s exposed another execution's verification: %+v", id.TurnID, suffix, previous.Verification)
		}
	}
	detail := response[domain.TaskDetails](t, f.request("GET", f.path(), "", "", ""), http.StatusOK)
	if detail.Status != domain.TaskSubmitted || detail.CurrentSubmissionID != f.submission.ID || detail.ActiveAttemptID != f.submission.AttemptID {
		t.Errorf("verifier affected the submission or original assignment: %+v", detail)
	}
	response[domain.Review](t, f.request("POST", f.path()+"/reviews", accept, "accept-passing-verdict", ""), http.StatusCreated)
}

func TestVerifierOtherTerminalReceiptsWithoutVerdict(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	f.start(t)
	for _, state := range []domain.RunState{domain.RunSucceeded, domain.RunAborted, domain.RunTruncated} {
		t.Run(string(state), func(t *testing.T) {
			requested := response[domain.Verification](t, f.verificationRequest(string(state)), http.StatusCreated)
			run, id := f.nextVerification(t)
			run.receipt <- domain.ExecutionReceipt{State: state, Process: process, Text: "运行器文字不代表验证结论"}
			f.waitRunState(t, id.TurnID, state)
			f.checkRequest(t, requested, state, id.TurnID, id.AttemptID, "")
		})
	}
	t.Run(string(domain.RunNotStarted), func(t *testing.T) {
		f.provider.failToStart.Store(true)
		requested := response[domain.Verification](t, f.verificationRequest("not-started"), http.StatusCreated)
		var attempt domain.Attempt
		waitFor(t, func() bool {
			items := response[domain.Page[domain.Attempt]](t, f.request("GET", f.path()+"/attempts", "", "", ""), http.StatusOK).Items
			if len(items) == 0 || items[0].ActorID != f.child.ID || items[0].State != domain.RunNotStarted {
				return false
			}
			attempt = items[0]
			return true
		})
		f.checkRequest(t, requested, domain.RunNotStarted, attempt.TurnID, attempt.ID, "")
	})
}

func TestVerifierReconciliationSettlesOnlyWithEvidence(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	f.start(t)
	for i, tc := range []struct {
		before, after domain.RunState
	}{
		{domain.RunUnknown, domain.RunFailedReconciled},
		{domain.RunCancelRequested, domain.RunAbortedAfterCrash},
	} {
		t.Run(string(tc.before), func(t *testing.T) {
			requested := response[domain.Verification](t, f.verificationRequest(string(tc.before)), http.StatusCreated)
			run, id := f.nextVerification(t)
			attempt := fmt.Sprintf("/api/v1/projects/%s/attempts/%s", id.ProjectID, id.AttemptID)
			if tc.before == domain.RunCancelRequested {
				response[domain.Attempt](t, f.request("POST", attempt+"/cancel", "", "cancel", ""), http.StatusAccepted)
			} else {
				run.receipt <- domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}
			}
			f.waitRunState(t, id.TurnID, tc.before)
			f.checkRequest(t, requested, tc.before, id.TurnID, id.AttemptID, "")
			body, err := json.Marshal(domain.ReconcileInput{Mode: domain.ReconcileNoWriteOps, Process: process})
			if err != nil {
				t.Fatal(err)
			}
			f.provider.inspect.Store(domain.ProcessMatching)
			response[any](t, f.request("POST", attempt+"/reconcile", string(body), "reconcile", ""), http.StatusPreconditionFailed)
			f.checkRequest(t, requested, tc.before, id.TurnID, id.AttemptID, "")
			f.provider.inspect.Store(domain.ProcessAbsent)
			first := response[domain.ReconcileResult](t, f.request("POST", attempt+"/reconcile", string(body), "reconcile", ""), http.StatusOK)
			replay := response[domain.ReconcileResult](t, f.request("POST", attempt+"/reconcile", string(body), "reconcile", ""), http.StatusOK)
			if first.AuditID == "" || first.AuditID != replay.AuditID || first.Attempt.State != tc.after {
				t.Errorf("terminal reconciliation replay = %+v after %+v", replay, first)
			}
			response[any](t, f.request("POST", attempt+"/reconcile", string(body), "duplicate-settlement", ""), http.StatusPreconditionFailed)
			if tc.before == domain.RunCancelRequested {
				run.receipt <- domain.ExecutionReceipt{State: domain.RunAborted, Process: process}
				select {
				case <-run.returned:
				case <-time.After(4 * time.Second):
					t.Fatal("provider did not deliver its late terminal receipt")
				}
				f.restart(t)
			}
			f.checkRequest(t, requested, tc.after, id.TurnID, id.AttemptID, "")
			if got := f.verifications(t); len(got) != i+1 {
				t.Errorf("reconciliation fabricated or duplicated verification records: %+v", got)
			}
		})
	}
}

func TestVerifierSuppressedBeforeAttempt(t *testing.T) {
	for _, scenario := range []string{"member left", "tool route lost"} {
		t.Run(scenario, func(t *testing.T) {
			f := newVerifierRuntimeFixture(t)
			f.reprobe(t, domain.AccountLoggedIn, true)
			original := response[domain.Verification](t, f.verificationRequest("original"), http.StatusCreated)
			f.checkRequest(t, original, "", "", "", "")
			var wakeID domain.ID
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				queue, err := r.WakeupQueue(100, domain.Wakeup{}, domain.WakeupProvider{ID: "test"})
				for _, w := range queue {
					if w.Reason == domain.VerifierWakeupPrefix+string(original.ID) {
						wakeID = w.ID
					}
				}
				return err
			}); err != nil || wakeID == "" {
				t.Fatalf("queued verifier wakeup = %q, %v", wakeID, err)
			}
			if scenario == "member left" {
				response[domain.Member](t, f.request("DELETE", channelAPI(f.scope)+"/members/"+string(f.child.ID), "", "leave", ""), http.StatusOK)
			} else {
				f.reprobe(t, domain.AccountLoggedIn, false)
			}
			watch, cancel := context.WithCancel(t.Context())
			defer cancel()
			changes, err := f.s.Events().Subscribe(watch, f.scope, "")
			if err != nil {
				t.Fatal(err)
			}
			f.start(t)
			waitFor(t, func() bool {
				var w domain.Wakeup
				if err := f.db.View(f.ctx, func(r domain.Reader) (err error) { w, err = r.Wakeup(wakeID); return err }); err != nil {
					t.Fatal(err)
				}
				return w.State == domain.WakeupSuppressed && w.AttemptID == ""
			})
			f.checkRequest(t, original, domain.RunNotStarted, "", "", "")
			select {
			case event := <-changes:
				if event.Type != domain.EventTask || event.EntityID != f.task.ID {
					t.Errorf("suppression must publish a task event, got %+v", event)
				}
			case <-time.After(2 * time.Second):
				t.Error("suppression did not notify the task page")
			}
			f.restart(t)
			f.checkRequest(t, original, domain.RunNotStarted, "", "", "")
			if scenario == "member left" {
				f.child = f.member(t, "替代验证成员", domain.Permanent)
			} else {
				f.reprobe(t, domain.AccountLoggedIn, true)
				replay := response[domain.Verification](t, f.verificationRequest("original"), http.StatusCreated)
				if replay.ID != original.ID {
					t.Fatalf("old key created another request: %q", replay.ID)
				}
			}
			replacement := response[domain.Verification](t, f.verificationRequest("new-verification"), http.StatusCreated)
			run, id := f.nextVerification(t)
			result := toolResponse[domain.Verification](t, f.tool(taskRun{request: run.request}, verifierMCP, "record_verification",
				`{"idempotency_key":"new-verdict","outcome":"passed","evidence":"已核对固定提交"}`))
			if replacement.ID == original.ID || result.RequestID != replacement.ID || result.TurnID != id.TurnID {
				t.Fatalf("new request did not run with its own verifier execution: %+v", result)
			}
			run.receipt <- domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}
			f.waitRunState(t, id.TurnID, domain.RunSucceeded)
			f.checkRequest(t, original, domain.RunNotStarted, "", "", "")
			if got := f.verifications(t); len(got) != 3 {
				t.Errorf("expected two requests and one verdict, got %+v", got)
			}
		})
	}
}
