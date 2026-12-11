package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestVerificationRequestRejectsOversizedTextBeforeQueue(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	path := f.path()
	text := strings.Repeat("a", 72<<10)
	var sub domain.Submission
	sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
		AttemptID: owner.identity.AttemptID, Summary: text,
	}, "submit-long-text", http.StatusCreated, &sub)
	if sub.Summary != text || sub.SubmittedBy != domain.LocalUser {
		t.Fatal("the user submission did not retain all 72 KiB")
	}
	for range 2 {
		w := f.requestVerifier(sub, f.child.ID)
		if w.Code == http.StatusCreated {
			queued := response[domain.Verification](t, w, http.StatusCreated)
			waitFor(t, func() bool {
				checks := response[domain.Page[verificationReadback]](t, f.request("GET", path+"/verifications", "", "", ""), http.StatusOK)
				for _, check := range checks.Items {
					if check.ID == queued.ID && check.ExecutionState == domain.RunNotStarted {
						t.Logf("the server queued an unstartable verification %s", queued.ID)
						return true
					}
				}
				return false
			})
		}
		problem := response[struct{ Error domain.Problem }](t, w, http.StatusPreconditionFailed).Error
		if problem.Code != domain.PreconditionFailed || !strings.Contains(problem.Message, "64 KiB") ||
			!strings.Contains(problem.Message, "成果") || !strings.Contains(problem.Message, "摘要") {
			t.Fatalf("missing guidance for a complete long-text submission: %+v", problem)
		}
	}
	checks := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), http.StatusOK)
	if len(checks.Items) != 0 {
		t.Fatalf("oversized text created verification records: %+v", checks.Items)
	}
	scope := domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
	history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: "安排独立验证"})
	if err != nil || len(history.Items) != 0 {
		t.Fatalf("budget rejection left a verification notice: %+v, %v", history.Items, err)
	}
	sliceRequest(t, f.server.Handler, "POST", path+"/reviews", domain.ReviewInput{
		SubmissionID: sub.ID, Outcome: domain.ReviewRejected, Reason: "改用固定成果版本交付正文",
	}, "reject-long-text", http.StatusCreated, nil)
	submissions := response[domain.Page[domain.Submission]](t, f.request("GET", path+"/submissions", "", "", ""), http.StatusOK)
	if len(submissions.Items) != 1 || submissions.Items[0].ID != sub.ID || submissions.Items[0].Summary != text {
		t.Fatal("the original long submission was changed or hidden")
	}
}

func TestVerificationRequestBudgetUsesRenderedContextAndReplays(t *testing.T) {
	description := strings.Repeat("d", 60<<10)
	f := collaborationSetupWithDescription(t, false, description)
	owner := f.next(t)
	defer func() {
		if owner.release != nil {
			close(owner.release)
		}
	}()
	path := f.path()
	var sub domain.Submission
	const summary = "普通文字交付，可逐项复核"
	sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
		AttemptID: owner.identity.AttemptID, Summary: summary,
	}, "submit-short-text", http.StatusCreated, &sub)
	first := response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	verifier := f.next(t)
	identity, err := f.s.AuthenticateVerifier(f.ctx, verifier.request.MCPToken)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(verifier.request.Prompt, "\n")
	var snapshot struct{ Description, Summary string }
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil || snapshot.Description != description || snapshot.Summary != summary {
		t.Fatalf("the normal verifier did not receive the complete description and summary: %v", err)
	}
	toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
		`{"idempotency_key":"verify-original-text","outcome":"passed","evidence":"已逐项核实纯文字交付"}`))
	close(verifier.release)
	f.waitForSettled(t, identity.TurnID)

	constraint := "约束：" + strings.Repeat("<", 900)
	var input domain.TaskWorkInput
	sliceRequest(t, f.server.Handler, "POST", path+"/work-inputs", domain.WorkInput{
		Content: constraint, Constraint: constraint,
	}, "add-rendered-budget-constraint", http.StatusCreated, &input)
	close(owner.release)
	owner.release = nil
	owner = f.next(t)
	f.confirmTaskInput(t, owner, input)
	var revised domain.Submission
	sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
		AttemptID: owner.identity.AttemptID, Summary: summary,
	}, "submit-expanded-context", http.StatusCreated, &revised)
	if revised.TaskRevision != input.TaskRevision || revised.TaskRevision <= sub.TaskRevision {
		t.Fatalf("the expanded context belongs to a new task revision: input=%d old=%d new=%d", input.TaskRevision, sub.TaskRevision, revised.TaskRevision)
	}
	replay := response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	if replay.ID != first.ID {
		t.Fatalf("the previous key did not replay its verification: %+v, want %s", replay, first.ID)
	}
	var problem struct{ Error domain.Problem }
	sliceRequest(t, f.server.Handler, "POST", path+"/verification-requests", domain.VerificationRequestInput{
		SubmissionID: revised.ID, VerifierMemberID: f.child.ID,
	}, "verify-with-expanded-context", http.StatusPreconditionFailed, &problem)
	if problem.Error.Code != domain.PreconditionFailed || !strings.Contains(problem.Error.Message, "约束") {
		t.Fatalf("missing expanded-context guidance: %+v", problem)
	}
	checks := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), http.StatusOK)
	if len(checks.Items) != 2 {
		t.Fatalf("budget failure changed the earlier request or verdict: %+v", checks.Items)
	}
}

func TestVerificationPromptCanUseCompleteLongPinnedText(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	text := strings.Repeat("资料，", 9<<10)
	var version domain.ArtifactVersion
	sliceRequest(t, f.server.Handler, "POST", channelAPI(f.scope)+"/artifacts", domain.PublishInput{
		Name: "完整交付正文", SourceTaskID: f.task.ID, Content: &text,
	}, "publish-long-version", http.StatusCreated, &version)
	ref := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	var sub domain.Submission
	path := f.path()
	sliceRequest(t, f.server.Handler, "POST", path+"/submissions", domain.SubmissionInput{
		AttemptID: owner.identity.AttemptID, Summary: "完整交付正文见钉选成果", Artifacts: []domain.ArtifactRef{ref},
	}, "submit-pinned-long-text", http.StatusCreated, &sub)
	response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	run := f.next(t)
	defer close(run.release)
	read := toolResponse[domain.ToolReadArtifactResult](t, f.tool(run, verifierMCP, "read_artifact",
		fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, ref.ArtifactID, ref.VersionID)))
	if read.ArtifactContent == nil || read.Version.ID != ref.VersionID || read.Content != text {
		t.Fatal("the complete long version was not delivered to the verifier")
	}
	toolResponse[domain.Verification](t, f.tool(run, verifierMCP, "record_verification",
		`{"idempotency_key":"verify-complete-pinned-text","outcome":"passed","evidence":"已复核完整钉选正文"}`))
	sliceRequest(t, f.server.Handler, "POST", path+"/reviews", domain.ReviewInput{
		SubmissionID: sub.ID, Outcome: domain.ReviewAccepted,
	}, "accept-pinned-long-text", http.StatusCreated, nil)
}

func TestQueuedVerificationRechecksRenderedBudgetAtLaunch(t *testing.T) {
	f := newVerifierRuntimeFixture(t)
	f.reprobe(t, domain.AccountLoggedIn, true)
	first := response[domain.Verification](t, f.verificationRequest("verify-before-expanded-context"), http.StatusCreated)
	var added []domain.Message
	for i := range 13 {
		content := fmt.Sprintf("补充约束：第 %d 项保留原始符号 %s", i+1, strings.Repeat("<", 900))
		added = append(added, storedVerificationSource(t, f.fixture, domain.MessageInput{Content: content}, key(content)))
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		head, err := tx.TaskFactHead(f.scope, f.task.ID)
		if err != nil {
			return err
		}
		for i, source := range added {
			if _, err := tx.LinkTaskMessage(domain.TaskMessageLink{Scope: source.Scope, TaskID: f.task.ID, MessageID: source.ID,
				LinkedBy: domain.LocalUser, Reason: "verification_budget_fixture", CreatedAt: source.CreatedAt}); err != nil {
				return err
			}
			if err := tx.InsertContextFact(domain.ContextFact{Scope: source.Scope, TaskID: f.task.ID, TaskRevision: f.submission.TaskRevision,
				Revision: head.Revision + int64(i) + 1, Kind: domain.FactConstraint, Content: source.Content,
				SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: time.Now().UTC(), Slot: 4}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	replay := response[domain.Verification](t, f.verificationRequest("verify-before-expanded-context"), http.StatusCreated)
	if replay.ID != first.ID {
		t.Fatalf("a queued request did not replay its original receipt: %+v, want %s", replay, first.ID)
	}
	f.start(t)
	var stopped domain.ID
	waitFor(t, func() bool {
		for _, check := range f.verifications(t) {
			if check.ID == first.ID && check.ExecutionState == domain.RunNotStarted {
				stopped = check.TurnID
				return true
			}
		}
		return false
	})
	run, err := f.s.AgentRun(f.ctx, stopped)
	if err != nil || run.Receipt == nil || !strings.Contains(run.Receipt.Reason, "上限 65536 字节") {
		t.Fatalf("queued verification did not retain the budget failure: %+v, %v", run.Receipt, err)
	}
	select {
	case <-f.provider.started:
		t.Fatal("verification started a provider with an oversized prompt")
	default:
	}
}
