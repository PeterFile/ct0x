package store

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func TestExecutorSwitchExistingInputRequiresCurrentAuthority(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	requireOK(t, f.db.Update(f.ctx, func(tx domain.Transaction) error {
		r := tx.(repository)
		requireOK(t, r.exec(`
			INSERT INTO tasks(id,project_id,channel_id,title,assignee_member_id,created_at) VALUES('task','p','c','核对','owner','1');
			INSERT INTO mandates(id,project_id,channel_id,task_id,task_revision_at_admission,policy_revision,objective,assignee_member_id,created_at)
				VALUES('mandate','p','c','task',1,'v1','目标','owner','1');
			INSERT INTO assignments(id,project_id,channel_id,task_id,mandate_id,worker_member_id,created_at)
				VALUES('assignment','p','c','task','mandate','owner','1');
		`))
		var previous domain.Attempt
		var wake domain.Wakeup
		for i, id := range []domain.ID{"source", "next"} {
			message := f.message(id)
			message.TaskID = "task"
			_, err := tx.InsertMessage(message)
			requireOK(t, err)
			requireOK(t, tx.InsertDelivery(domain.Delivery{ID: id, Scope: f.scope, MessageID: id, RecipientMemberID: "owner", State: domain.DeliveryQueued, CreatedAt: f.at}))
			wake = domain.Wakeup{ID: id, Scope: f.scope, DeliveryID: id, MemberID: "owner", TaskID: "task", AssignmentID: "assignment", Reason: "task_input", State: domain.WakeupClaimed, CreatedAt: f.at, UpdatedAt: f.at}
			turn := domain.Turn{ID: id, Scope: f.scope, TaskID: "task", SessionID: id, MemberID: "owner", DeliveryID: id, WakeupID: id, ClaimToken: string(id), State: domain.RunStarting, CreatedAt: f.at, UpdatedAt: f.at}
			if i == 0 {
				wake.State, wake.Reason = domain.WakeupSettled, "authorized_work"
				turn.State, turn.AcceptedAt, turn.CancelRequestedAt = domain.RunAborted, &f.at, &f.at
				turn.Receipt = &domain.ExecutionReceipt{State: domain.RunAborted, FinishedAt: &f.at}
			}
			requireOK(t, tx.SaveWakeup(wake))
			requireOK(t, tx.SaveSession(domain.Session{ID: id, Scope: f.scope, MemberID: "owner", TaskID: "task", Generation: int64(i + 1), CompactionState: domain.CompactionIdle, CreatedAt: f.at, UpdatedAt: f.at}))
			requireOK(t, tx.InsertTurn(turn))
			attempt := domain.Attempt{ID: id, ProjectID: "p", ChannelID: "c", TaskID: "task", TaskRevision: 1, AssignmentID: "assignment", ActorID: "owner", TurnID: id, State: turn.State, CancelRequestedAt: turn.CancelRequestedAt, CreatedAt: f.at, UpdatedAt: f.at}
			requireOK(t, tx.SaveAttempt(attempt))
			wake.AttemptID = id
			requireOK(t, tx.SaveWakeup(wake))
			if i == 0 {
				previous = attempt
			}
		}
		requireOK(t, r.exec(`INSERT INTO task_work_inputs(id,source_id,source_message_id,project_id,channel_id,task_id,task_revision,mandate_id,assignment_id,worker_member_id,content,created_at)
			VALUES('input','next','next','p','c','task',1,'mandate','assignment','owner','用户排队内容','1')`))
		x := domain.TaskExecutorSwitch{ExecutorSwitch: domain.ExecutorSwitch{ID: "switch", TurnID: "source", Status: domain.SwitchWaiting, Target: domain.BotModel{ProviderID: "other", Model: "pro"}},
			Scope: f.scope, MemberID: "owner", TaskID: "task", TaskRevision: 1, AssignmentID: "assignment", MandateID: "mandate", AuthorityGeneration: 1, AttemptID: "source"}
		requireOK(t, tx.SaveTurnRoute("next", x.Route()))
		requireOK(t, tx.SaveExecutorSwitch(x, ""))
		x.Status = domain.SwitchStopping
		requireOK(t, tx.SaveExecutorSwitch(x, domain.SwitchWaiting))
		x.Status = domain.SwitchCancelled
		if err := tx.SaveExecutorSwitch(x, domain.SwitchWaiting); !errors.Is(err, domain.Conflict) {
			t.Fatalf("过时撤销覆盖了停止请求 %v", err)
		}
		x.Status = domain.SwitchReady
		requireOK(t, tx.SaveExecutorSwitch(x, domain.SwitchStopping))
		x.Status, x.WakeupID, x.DeliveryID = domain.SwitchApplied, wake.ID, wake.DeliveryID
		requireOK(t, tx.SaveExecutorSwitch(x, domain.SwitchReady))
		check := func(want bool) {
			t.Helper()
			bound, err := tx.ExecutorSwitchMatches(x, wake)
			requireOK(t, err)
			tree, err := tx.WorktreeContinuationMatches(wake, previous)
			requireOK(t, err)
			if bound != want || tree != want {
				t.Fatalf("切换来源 %v，工作树 %v，预期 %v", bound, tree, want)
			}
		}
		check(true)
		requireOK(t, r.exec(`UPDATE task_executor_switches SET authority_generation=2`))
		check(false)
		return nil
	}))
}
