package platform_test

import (
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

func TestACPLateAcceptanceRecordsInputWithoutRestoringAuthority(t *testing.T) {
	f, owner, listener := newExperiencePreparationFixture(t, domain.ToolSubmitResult, domain.ToolProposeTaskDecision)
	api := libraryAPI(t, f)
	_, _, task := approvePreparationParent(t, f, api)
	turn := listener.next(t)

	projection, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
	if err != nil || len(projection.Items) != 1 || projection.Items[0].TaskID != task.ID {
		t.Fatalf("active ACP run count = %d, error = %v", len(projection.Items), err)
	}
	original := projection.Items[0]
	if original.AcceptedAt != nil || original.Process.PID <= 1 {
		t.Fatalf("expected bound process without input receipt: pid=%d accepted=%t", original.Process.PID, original.AcceptedAt != nil)
	}

	submission := toolResponse[domain.Submission](t, turn.call(t, domain.ToolSubmitResult, domain.ToolSubmitInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "late-acp-submission"},
		Summary:   "旧 CSV 兼容原表头",
	}, false))
	path := channelAPI(f.scope) + "/tasks/" + string(task.ID) + "/reviews"
	libraryResponse[domain.Review](t, libraryRequest(t, api, http.MethodPost, path, "accept-before-acp-receipt", "",
		domain.ReviewInput{SubmissionID: submission.ID, Outcome: domain.ReviewAccepted}), http.StatusCreated)

	sessions, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("missing archived ACP session: %+v, %v", sessions.Items, err)
	}
	archived := sessions.Items[0]
	if archived.ID != original.SessionID || archived.ArchivedAt == nil || archived.DeliveredThroughSequence != 0 {
		t.Fatalf("unproved provider input advanced the archived session: %+v", archived)
	}

	lateTool := libraryResponse[libraryRPCResult](t, turn.call(t, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "late-acp-decision"},
		Question:  "已经接纳后试图继续请求决定",
	}, false), http.StatusOK)
	if !lateTool.Result.IsError || libraryToolPayload[domain.Problem](t, lateTool, true).Code != domain.PreconditionFailed {
		t.Fatal("the closed assignment allowed a new tool write")
	}

	turn.finish(t)
	var finished domain.AgentRun
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].ID != original.ID {
			return false
		}
		finished = runs.Items[0]
		return finished.State != domain.RunStarting && finished.State != domain.RunRunning
	})
	if finished.SessionID != archived.ID || finished.State != domain.RunSucceeded || finished.AcceptedAt == nil ||
		finished.Receipt == nil || finished.Receipt.AcceptedAt == nil || finished.Receipt.State != domain.RunSucceeded {
		t.Fatalf("ACP receipt did not settle the original turn: state=%s accepted=%t reason=%q", finished.State, finished.AcceptedAt != nil, finished.Reason)
	}

	sessions, err = f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("missing original archived ACP session after terminal receipt: %+v, %v", sessions.Items, err)
	}
	after := sessions.Items[0]
	if after.ID != archived.ID || after.Generation != archived.Generation || after.ContextRevision != archived.ContextRevision ||
		after.NativeSessionID != archived.NativeSessionID || after.DeliveredThroughSequence != archived.DeliveredThroughSequence {
		t.Fatalf("late acceptance changed reusable native context: before=%+v after=%+v", archived, after)
	}
}
