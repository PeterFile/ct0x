package platform_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestIndependentVerifierUsesDeliveredReportAuthorship(t *testing.T) {
	for _, scenario := range []struct {
		name, report string
		revise       bool
	}{
		{name: "current report author", report: "完整交付：样本全部符合要求"},
		{name: "no report"},
		{name: "previous revision report", report: "旧版交付：样本符合旧标准", revise: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer func() {
				if owner.release != nil {
					close(owner.release)
				}
			}()
			path := f.path()
			delegateArgs := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请撰写样本核查报告"}`, f.child.ID)
			delegation := response[domain.WorkDelegation](t, f.request("POST", path+"/delegations", delegateArgs, "delegate-report", ""), http.StatusCreated)
			child := f.next(t)
			if scenario.report != "" {
				args := fmt.Sprintf(`{"idempotency_key":"deliver-report","task_id":%q,"delegation_id":%q,"report":%q}`,
					f.task.ID, delegation.ID, scenario.report)
				report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
				if report.Kind != "delivered" || report.AuthorID != f.child.ID || report.TaskRevision != delegation.TaskRevision {
					t.Fatalf("report provenance = %+v", report)
				}
			}
			close(child.release)
			f.waitForSettled(t, child.identity.TurnID)
			if scenario.revise {
				input := response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs",
					`{"content":"只采纳新版样本","constraint":"核对新版样本"}`, "revise-task", ""), http.StatusCreated)
				close(owner.release)
				owner.release = nil
				owner = f.next(t)
				confirm := fmt.Sprintf(`{"idempotency_key":"confirm-revision","work_input_id":%q}`, input.ID)
				toolResponse[domain.TaskWorkInput](t, f.tool(owner, domain.MemberMCPPath, "confirm_work_input", confirm))
			}
			sub := toolResponse[domain.Submission](t, f.tool(owner, domain.MemberMCPPath, "submit_result",
				`{"idempotency_key":"submit-report","summary":"核查结论：所有样本均达标"}`))
			if sub.SubmittedBy != f.owner.ID || len(sub.Artifacts) != 0 || (sub.TaskRevision != delegation.TaskRevision) != scenario.revise {
				t.Fatalf("submission provenance = %+v, delegation revision = %d", sub, delegation.TaskRevision)
			}
			candidates := response[domain.VerificationCandidatePage](t, f.request("GET", path+"/verification-candidates?submission_id="+string(sub.ID),
				"", "", ""), http.StatusOK)
			allowed := scenario.report == "" || scenario.revise
			contains := func(member domain.ID) bool {
				return slices.ContainsFunc(candidates.Items, func(candidate domain.Member) bool { return candidate.ID == member })
			}
			if contains(f.child.ID) != allowed || !contains(f.coordinator.ID) {
				t.Errorf("reported = %t, revised = %t, verifier candidates = %+v", scenario.report != "", scenario.revise, candidates.Items)
			}
			if !allowed {
				response[any](t, f.requestVerifier(sub, f.child.ID), http.StatusForbidden)
				checks := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), http.StatusOK)
				if len(checks.Items) != 0 {
					t.Fatalf("forbidden author created verification records: %+v", checks.Items)
				}
				response[domain.Verification](t, f.requestVerifier(sub, f.coordinator.ID), http.StatusCreated)
			} else {
				response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
			}
			verifier := f.next(t)
			defer close(verifier.release)
			toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
				`{"idempotency_key":"verify-text","outcome":"passed","evidence":"固定提交与验收条件一致"}`))
			accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
			response[domain.Review](t, f.request("POST", path+"/reviews", accept, "accept-text", ""), http.StatusCreated)
		})
	}
}

func TestIndependentVerifierRechecksDeliveredReportAuthorship(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	path := f.path()
	delegateArgs := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请撰写交付正文"}`, f.child.ID)
	delegation := response[domain.WorkDelegation](t, f.request("POST", path+"/delegations", delegateArgs, "delegate-report", ""), http.StatusCreated)
	child := f.next(t)
	close(child.release)
	f.waitForSettled(t, child.identity.TurnID)
	sub := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	pending := response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), http.StatusCreated)
	verifier := f.next(t)
	defer func() {
		if verifier.release != nil {
			close(verifier.release)
		}
	}()
	identity, err := f.s.AuthenticateVerifier(f.ctx, verifier.request.MCPToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		created := time.Now().UTC()
		msg, err := tx.InsertMessage(domain.Message{ID: "restored-report-message", Scope: delegation.Scope,
			SenderID: f.child.ID, SourceKind: domain.SourceMember, Content: "已交付", CreatedAt: created})
		if err != nil {
			return err
		}
		delivery := domain.Delivery{ID: "restored-report-delivery", Scope: delegation.Scope, MessageID: msg.ID,
			RecipientMemberID: f.owner.ID, State: domain.DeliveryQueued, CreatedAt: created}
		if err := tx.InsertDelivery(delivery); err != nil {
			return err
		}
		return tx.InsertWorkReport(domain.WorkReport{ID: "restored-report", Scope: delegation.Scope, TaskID: f.task.ID,
			DelegationID: delegation.ID, MemberID: f.child.ID, AuthorTurnID: child.identity.TurnID,
			NoticeMessageID: msg.ID, DeliveryID: delivery.ID, Report: msg.Content, CreatedAt: created})
	}); err != nil {
		t.Fatal(err)
	}
	args := `{"idempotency_key":"record-as-author","outcome":"passed","evidence":"已核对全文"}`
	result := response[libraryRPCResult](t, f.tool(verifier, verifierMCP, "record_verification", args), http.StatusOK)
	if !result.Result.IsError {
		t.Errorf("running verifier retained author access: %+v", result)
	} else {
		if problem := libraryToolPayload[domain.Problem](t, result, true); problem.Code != domain.Forbidden {
			t.Errorf("verifier author problem = %+v, want forbidden", problem)
		}
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			old, err := tx.Verification(identity.Scope, pending.ID)
			if err != nil {
				return err
			}
			old.ID, old.Outcome, old.Evidence = "restored-verdict", domain.VerificationPassed, "已核对全文"
			old.TurnID, old.AttemptID = identity.TurnID, identity.AttemptID
			old.CreatedAt = time.Now().UTC()
			return tx.InsertVerification(identity.Scope, old)
		}); err != nil {
			t.Fatal(err)
		}
	}
	accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	response[any](t, f.request("POST", path+"/reviews", accept, "reject-author-verdict", ""), http.StatusConflict)
	history := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), http.StatusOK)
	if !slices.ContainsFunc(history.Items, func(check domain.Verification) bool {
		return check.Outcome == domain.VerificationPassed && check.VerifierID == f.child.ID && check.ID == "restored-verdict"
	}) {
		t.Fatalf("stored author verdict unavailable in history: %+v", history.Items)
	}
	close(verifier.release)
	verifier.release = nil
	f.waitForSettled(t, identity.TurnID)
	response[domain.Verification](t, f.requestVerifier(sub, f.coordinator.ID), http.StatusCreated)
	independent := f.next(t)
	defer close(independent.release)
	toolResponse[domain.Verification](t, f.tool(independent, verifierMCP, "record_verification",
		`{"idempotency_key":"record-independent","outcome":"passed","evidence":"对应文本已独立复核"}`))
	response[domain.Review](t, f.request("POST", path+"/reviews", accept, "accept-independent-verdict", ""), http.StatusCreated)
}
