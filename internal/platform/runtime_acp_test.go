package platform_test

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type acpCancelUnavailable struct{ domain.GatedLaunchProvider }

func (acpCancelUnavailable) Cancel(context.Context, domain.ProcessIdentity, string) error {
	return domain.Unavailable
}

func TestACPLateAcceptanceRecordsInputWithoutRestoringAuthority(t *testing.T) {
	f, owner, listener := experiencePreparationFixture(t, true, domain.ToolProposeTaskDecision)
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

	stopped, err := f.s.CancelTask(f.ctx, f.scope, task.ID, "停止核对", key("stop-before-acp-receipt"))
	if err != nil || stopped.Status != domain.TaskCancelled {
		t.Fatalf("ACP 收讫前未能停止工作 %v", err)
	}

	sessions, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("missing archived ACP session: %+v, %v", sessions.Items, err)
	}
	archived := sessions.Items[0]
	if archived.ID != original.SessionID || archived.ArchivedAt == nil || archived.DeliveredThroughSequence != 0 {
		t.Fatalf("unproved provider input advanced the archived session: %+v", archived)
	}

	lateTool := turn.call(t, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "late-acp-decision"},
		Question:  "停止后仍试图提问",
	}, false)
	if lateTool.Code != http.StatusUnauthorized {
		t.Fatalf("停止后旧轮次仍可使用原凭据，HTTP %d", lateTool.Code)
	}

	turn.finish(t)
	var finished domain.AgentRun
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].ID != original.ID {
			return false
		}
		finished = runs.Items[0]
		return finished.State != domain.RunStarting && finished.State != domain.RunRunning && finished.State != domain.RunCancelRequested
	})
	if finished.SessionID != archived.ID || finished.State != domain.RunSucceeded || finished.AcceptedAt == nil ||
		finished.Receipt == nil || finished.Receipt.AcceptedAt == nil || finished.Receipt.State != domain.RunSucceeded {
		t.Fatalf("ACP receipt did not settle the original turn: state=%s accepted=%t reason=%q", finished.State, finished.AcceptedAt != nil, finished.Reason)
	}

	afterStop, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || afterStop.Status != domain.TaskCancelled || afterStop.Assignment != nil || afterStop.CompletedAt != nil {
		t.Fatalf("迟到回执恢复了已停止的任务 %v", err)
	}
	sessions, err = f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(sessions.Items) != 1 {
		t.Fatalf("missing original archived ACP session after terminal receipt: %+v, %v", sessions.Items, err)
	}
	after := sessions.Items[0]
	if after.ID != archived.ID || after.ArchivedAt == nil || !after.ArchivedAt.Equal(*archived.ArchivedAt) || after.Generation != archived.Generation || after.ContextRevision != archived.ContextRevision ||
		after.NativeSessionID != archived.NativeSessionID || after.DeliveredThroughSequence != archived.DeliveredThroughSequence {
		t.Fatalf("late acceptance changed reusable native context: before=%+v after=%+v", archived, after)
	}
}
