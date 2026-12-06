package platform_test

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
	"agentworkspace/internal/webassets"
)

func TestAutomaticVerificationWaitsForAuthorAndSurvivesRestart(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)

	saveAutomaticVerificationPolicy(t, f, os.Getenv("AW_AUTO_VERIFICATION_BROWSER"))
	f.message(t, domain.MessageInput{ThreadID: f.task.ThreadID, Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{f.child.ID},
		Content: "请先保持验证者的普通对话进行中"}, key("hold verifier session"))
	occupied := f.next(t)
	defer close(occupied.release)
	if occupied.identity.MemberID != f.child.ID {
		t.Fatalf("ordinary run used the wrong member: %+v", occupied.identity)
	}

	checks := func() []domain.Verification {
		t.Helper()
		return response[domain.Page[domain.Verification]](t,
			f.request(http.MethodGet, f.path()+"/verifications", "", "", ""), http.StatusOK).Items
	}
	waitWithoutDispatch := func(phase string) {
		t.Helper()
		timer := time.NewTimer(1200 * time.Millisecond)
		defer timer.Stop()
		select {
		case run := <-f.running:
			t.Fatalf("%s dispatched an unexpected run to %q", phase, run.request.MCPURL)
		case <-timer.C:
		}
	}

	submission := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	if submission.ID == "" || submission.Pending || submission.AttemptID != owner.identity.AttemptID {
		t.Fatalf("submission = %+v", submission)
	}
	if replay := f.submitForVerification(t, owner, []domain.ArtifactRef{}); replay.ID != submission.ID {
		t.Fatalf("submission retry = %+v", replay)
	}
	waitWithoutDispatch("author still running")
	if entries := checks(); len(entries) != 0 {
		t.Fatalf("author still running, verifications = %+v", entries)
	}

	owner.outcome <- domain.RunSucceeded
	var entries []domain.Verification
	waitFor(t, func() bool {
		entries = checks()
		return len(entries) != 0
	})
	if len(entries) != 1 || entries[0].ID == "" || entries[0].VerifierID != f.child.ID ||
		entries[0].SubmissionID != submission.ID || entries[0].Outcome != domain.VerificationPending || entries[0].TurnID != "" {
		t.Fatalf("pending automatic verification = %+v", entries)
	}
	requestID := entries[0].ID
	manual := response[domain.Verification](t, f.requestVerifier(submission, f.child.ID), http.StatusCreated)
	if manual.ID != requestID || len(checks()) != 1 {
		t.Fatalf("manual request should reuse the queued automatic verification, got %+v", manual)
	}
	occupied.outcome <- domain.RunSucceeded
	verifier := f.next(t)
	defer close(verifier.release)
	if !strings.HasSuffix(verifier.request.MCPURL, verifierMCP) || !verifier.request.SingleUse {
		t.Fatalf("automatic run did not use an independent verifier session")
	}
	body := fmt.Sprintf("{\"submission_id\":%q,\"verifier_member_id\":%q}", submission.ID, f.child.ID)
	manual = response[domain.Verification](t, f.request(http.MethodPost, f.path()+"/verification-requests",
		body, "verification-while-running", ""), http.StatusCreated)
	if manual.ID != requestID || len(checks()) != 1 {
		t.Fatalf("manual request should reuse the active automatic verification, got %+v", manual)
	}
	verdict := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
		`{"idempotency_key":"record-automatic","outcome":"passed","evidence":"本次提交符合验收条件"}`))
	if verdict.ID == "" || verdict.RequestID != requestID || verdict.VerifierID != f.child.ID ||
		verdict.SubmissionID != submission.ID || verdict.Outcome != domain.VerificationPassed {
		t.Fatalf("automatic verification result = %+v", verdict)
	}
	verifier.outcome <- domain.RunSucceeded
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, verdict.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		return run.State == domain.RunSucceeded
	})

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
	f.server, err = httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitWithoutDispatch("service restart")
	entries = checks()
	if len(entries) != 2 || entries[0].ID != verdict.ID || entries[1].ID != requestID {
		t.Fatalf("persisted automatic verification = %+v", entries)
	}
	detail := response[domain.TaskDetails](t, f.request(http.MethodGet, f.path(), "", "", ""), http.StatusOK)
	if detail.Status != domain.TaskSubmitted || detail.CurrentSubmissionID != submission.ID {
		t.Fatalf("task after automatic verification = %+v", detail)
	}
	accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, submission.ID)
	review := response[domain.Review](t, f.request(http.MethodPost, f.path()+"/reviews", accept, "human-acceptance", ""), http.StatusCreated)
	if review.SubmissionID != submission.ID || review.ReviewedBy != domain.LocalUser {
		t.Fatalf("human review = %+v", review)
	}
}

func TestAutomaticVerificationHoldsPersistedQueueWhileArchived(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)

	submission := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	owner.outcome <- domain.RunSucceeded
	f.waitForSettled(t, owner.identity.TurnID)
	saveAutomaticVerificationPolicy(t, f, "")
	channelPath := channelAPI(f.scope)
	policy := response[domain.Policy](t, f.request(http.MethodGet, channelPath+"/policy", "", "", ""), http.StatusOK)
	archived := response[domain.Channel](t, f.request(http.MethodPatch, channelPath,
		`{"archived":true}`, "archive-before-verification-replay", ""), http.StatusOK)
	if archived.ArchivedAt == nil {
		t.Fatal("channel was not archived")
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		project, err := tx.Project(f.scope.ProjectID)
		if err != nil {
			return err
		}
		job := domain.AutomaticVerification{Scope: owner.identity.Scope, NodeID: "different-node",
			TaskID: f.task.ID, PolicyID: policy.ID, PolicyRevision: policy.Revision,
			VerificationRequestInput: domain.VerificationRequestInput{SubmissionID: submission.ID, VerifierMemberID: f.child.ID}}
		if err := tx.EnqueueAutomaticVerification(job); !errors.Is(err, domain.PreconditionFailed) {
			return fmt.Errorf("job with a different node matched this project: %v", err)
		}
		job.NodeID = project.NodeID
		return tx.EnqueueAutomaticVerification(job)
	}); err != nil {
		t.Fatal(err)
	}
	response[any](t, f.requestVerifier(submission, f.child.ID), http.StatusConflict)
	select {
	case unexpected := <-f.running:
		t.Fatalf("the archived scope dispatched a verification to %q", unexpected.request.MCPURL)
	case <-time.After(1200 * time.Millisecond):
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		project, err := r.Project(f.scope.ProjectID)
		if err != nil {
			return err
		}
		jobs, err := r.AutomaticVerificationQueue(0, 8)
		if err != nil {
			return err
		}
		if len(jobs) != 1 || jobs[0].Scope != owner.identity.Scope || jobs[0].NodeID != project.NodeID || jobs[0].SubmissionID != submission.ID {
			return fmt.Errorf("archive changed the queued scope: %+v", jobs)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rows := response[domain.Page[domain.Verification]](t,
		f.request(http.MethodGet, f.path()+"/verifications", "", "", ""), http.StatusOK).Items; len(rows) != 0 {
		t.Fatalf("archived scope contains verification work: %+v", rows)
	}
	restored := response[domain.Channel](t, f.request(http.MethodPatch, channelPath,
		`{"archived":false}`, "restore-before-verification-replay", ""), http.StatusOK)
	if restored.ArchivedAt != nil {
		t.Fatal("channel was not restored")
	}
	run := f.next(t)
	defer close(run.release)
	if !strings.HasSuffix(run.request.MCPURL, verifierMCP) {
		t.Fatalf("restored scope did not dispatch an independent verifier: %q", run.request.MCPURL)
	}
	rows := response[domain.Page[domain.Verification]](t,
		f.request(http.MethodGet, f.path()+"/verifications", "", "", ""), http.StatusOK).Items
	if len(rows) != 1 || rows[0].SubmissionID != submission.ID || rows[0].VerifierID != f.child.ID {
		t.Fatalf("restored scope did not resume exactly one queued verification: %+v", rows)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		request, err := r.Verification(owner.identity.Scope, rows[0].ID)
		if err != nil {
			return err
		}
		if !request.Automatic || request.PolicyID != policy.ID {
			return fmt.Errorf("restored request lost its persisted automatic policy: %+v", request)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticVerificationWaitsForUnknownAuthor(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	saveAutomaticVerificationPolicy(t, f, "")
	f.submitForVerification(t, owner, []domain.ArtifactRef{})
	owner.outcome <- domain.RunUnknown
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		if err != nil {
			t.Fatal(err)
		}
		return run.State == domain.RunUnknown
	})
	select {
	case run := <-f.running:
		t.Fatalf("unknown author dispatched an unexpected run to %q", run.request.MCPURL)
	case <-time.After(1200 * time.Millisecond):
	}
	entries := response[domain.Page[domain.Verification]](t,
		f.request(http.MethodGet, f.path()+"/verifications", "", "", ""), http.StatusOK).Items
	if len(entries) != 0 {
		t.Fatalf("unknown author, verifications = %+v", entries)
	}
}

func TestAutomaticVerificationPolicyRestrictsVerifierScope(t *testing.T) {
	f := newFixture(t)
	allowed := f.member(t, "允许的成员", domain.Permanent)
	excluded := f.member(t, "未获允许的成员", domain.Permanent)
	other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "其他频道"}, key("auto verification other channel"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.s.SaveMember(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: other.ID}, "",
		domain.MemberInput{Name: "其他频道成员", Role: "验证", ProviderID: "test"}, key("foreign verification member"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		member domain.ID
		want   error
	}{
		{member: foreign.ID, want: domain.NotFound},
		{member: excluded.ID, want: domain.Forbidden},
	} {
		_, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true, AutoVerifierMemberID: tc.member,
			AllowedWorkerIDs: []domain.ID{allowed.ID}}, key("select automatic verifier "+string(tc.member)))
		if !errors.Is(err, tc.want) {
			t.Fatalf("policy allowed invalid verifier %q: got %v, want %v", tc.member, err, tc.want)
		}
	}
	configured := domain.PolicyInput{Enabled: true, AutoVerifierMemberID: allowed.ID, AllowedWorkerIDs: []domain.ID{allowed.ID}}
	if _, err := f.s.SavePolicy(f.ctx, f.scope, configured, key("active automatic verifier")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.LeaveMember(f.ctx, f.scope, allowed.ID, key("automatic verifier left")); err != nil {
		t.Fatal(err)
	}
	configured.Enabled = false
	disabled, err := f.s.SavePolicy(f.ctx, f.scope, configured, key("stop automatic verification"))
	if err != nil || disabled.Enabled || disabled.AutoVerifierMemberID != allowed.ID {
		t.Fatalf("disable after verifier leaves = %+v, %v", disabled, err)
	}
	configured.Enabled = true
	if _, err := f.s.SavePolicy(f.ctx, f.scope, configured, key("resume automatic verification")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("enabled automatic verification with departed member: %v", err)
	}
}

func TestScopeDeleteCleansAutomaticVerificationQueue(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)

	submission := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	owner.outcome <- domain.RunSucceeded
	f.waitForSettled(t, owner.identity.TurnID)
	saveAutomaticVerificationPolicy(t, f, "")
	channelPath := channelAPI(f.scope)
	policy := response[domain.Policy](t, f.request(http.MethodGet, channelPath+"/policy", "", "", ""), http.StatusOK)
	archived := response[domain.Channel](t, f.request(http.MethodPatch, channelPath,
		`{"archived":true}`, "archive-before-purge-auto-verification", ""), http.StatusOK)
	if archived.ArchivedAt == nil {
		t.Fatal("channel was not archived")
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		project, err := tx.Project(f.scope.ProjectID)
		if err != nil {
			return err
		}
		return tx.EnqueueAutomaticVerification(domain.AutomaticVerification{
			Scope: owner.identity.Scope, NodeID: project.NodeID, TaskID: f.task.ID,
			PolicyID: policy.ID, PolicyRevision: policy.Revision,
			VerificationRequestInput: domain.VerificationRequestInput{SubmissionID: submission.ID, VerifierMemberID: f.child.ID},
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		record := domain.IdempotencyRecord{
			Operation: "request_automatic_verification", ActorID: domain.Platform,
			ScopeID: f.scope.ChannelID, Key: strings.Repeat("b", 64), PayloadSHA256: strings.Repeat("b", 64),
			Result: []byte(`{"id":"v-replay"}`), CreatedAt: time.Now().UTC(),
		}
		if _, err := tx.ReserveIdempotency(record); err != nil {
			return err
		}
		return tx.CompleteIdempotency(record)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DeleteScope(f.ctx, domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID},
		domain.ScopeDeleteInput{ConfirmName: archived.Name}, key("purge queued auto verification")); err != nil {
		t.Fatalf("purge archived channel with queued auto verification: %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		jobs, err := r.AutomaticVerificationQueue(0, 8)
		if err != nil {
			return err
		}
		if len(jobs) != 0 {
			return fmt.Errorf("purged channel retained queued automatic verification: %+v", jobs)
		}
		prior, err := r.Idempotency(domain.IdempotencyRecord{
			Operation: "request_automatic_verification", ActorID: domain.Platform,
			ScopeID: f.scope.ChannelID, Key: strings.Repeat("b", 64), PayloadSHA256: strings.Repeat("b", 64),
		})
		if prior != nil || !errors.Is(err, domain.NotFound) {
			return fmt.Errorf("purged channel retained auto-verification idempotency: %+v %v", prior, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func saveAutomaticVerificationPolicy(t *testing.T, f collaborationFixture, browserScript string) {
	t.Helper()
	path := channelAPI(f.scope) + "/policy"
	if browserScript != "" {
		verifyAutomaticPolicyBrowser(t, f, browserScript)
	} else {
		body := fmt.Sprintf(`{"tier":"read_only_collab","enabled":true,"allow_preparation":true,"coordinator_member_id":%q,"auto_verifier_member_id":%q}`,
			f.coordinator.ID, f.child.ID)
		response[domain.Policy](t, f.request(http.MethodPut, path, body, "automatic-verification", ""), http.StatusOK)
	}
	policy := response[domain.Policy](t, f.request(http.MethodGet, path, "", "", ""), http.StatusOK)
	if policy.AutoVerifierMemberID != f.child.ID {
		t.Fatalf("saved verification member = %q, want %q", policy.AutoVerifierMemberID, f.child.ID)
	}
}

func verifyAutomaticPolicyBrowser(t *testing.T, f collaborationFixture, script string) {
	t.Helper()
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	command := exec.CommandContext(t.Context(), "bash", script, "http://"+listener.Addr().String())
	command.Dir = filepath.Dir(script)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("自动验证策略浏览器验收失败：%v\n%s", err, output)
	}
}
