package platform_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestTaskDependenciesRestorePendingInput(t *testing.T) {
	for _, outcome := range []string{"confirmed", "unconfirmed", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			f := collaborationSetup(t, false)
			parent := f.next(t)
			child := createDependencyTask(t, f.fixture, "核对明细", f.child.ID, f.task.ID)
			request := domain.WorkInput{Content: "标注本周的退款日期"}
			input, err := f.s.AddWorkInput(f.ctx, f.scope, child.ID, request, key("pending"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.SetTaskPause(f.ctx, f.scope, child.ID, true, key("pause")); err != nil {
				t.Fatal(err)
			}
			restore := func(k string) error {
				t.Helper()
				stopped, err := f.s.CancelTask(f.ctx, f.scope, child.ID, "停止核对", key("stop-"+k))
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.s.RestoreTask(f.ctx, f.scope, child.ID, domain.RestoreTaskInput{CancelledAt: stopped.CancelledAt}, key("restore-"+k))
				return err
			}
			if err := restore("waiting"); err != nil {
				t.Fatal(err)
			}
			restored := checkDependencyTask(t, f.fixture, child.ID, domain.TaskWaitingDependencies, 0)
			if restored.PauseState != "" || restored.Assignment == nil || restored.Assignment.ID == input.AssignmentID || !slices.ContainsFunc(restored.Activity, func(item domain.TaskEvent) bool { return item.Kind == "resumed" }) {
				t.Fatal("恢复未结束原暂停状态并建立新指派")
			}
			receipt, err := f.s.AddWorkInput(f.ctx, f.scope, child.ID, request, key("pending"))
			if err != nil || receipt.ID != input.ID || receipt.AssignmentID != input.AssignmentID || receipt.MandateID != input.MandateID {
				t.Fatalf("原补充回执发生变化 %v", err)
			}
			checkInput := func(state string) {
				t.Helper()
				items, err := f.s.WorkInputs(f.ctx, f.scope, child.ID, domain.PageQuery{})
				if err != nil || len(items.Items) != 1 {
					t.Fatalf("补充记录丢失或重复 %v %v", items.Items, err)
				}
				current := items.Items[0]
				if current.ID != input.ID || current.SourceMessageID != input.SourceMessageID || current.AssignmentID != restored.Assignment.ID ||
					current.MandateID != restored.Assignment.MandateID || current.Status != state {
					t.Fatalf("补充记录与恢复时的指派不符 %+v", current)
				}
			}
			checkInput("pending")
			close(parent.release)
			run := f.next(t)
			var packet struct {
				Inputs []contextpack.WorkInput `json:"work_inputs"`
			}
			if err := json.Unmarshal([]byte(run.request.Prompt), &packet); err != nil || run.identity.TaskID != child.ID || len(packet.Inputs) != 1 ||
				packet.Inputs[0].ID != input.ID || packet.Inputs[0].SourceMessageID != input.SourceMessageID {
				t.Fatalf("负责人未收到原补充 %+v %v", packet.Inputs, err)
			}
			switch outcome {
			case "unconfirmed":
				close(run.release)
				f.waitForSettled(t, run.identity.TurnID)
				checkDependencyTask(t, f.fixture, child.ID, domain.TaskBlocked, 1)
				checkInput("pending")
			case "unknown":
				run.outcome <- domain.RunUnknown
				awaitWorkspaceMCPWriteState(t, f.fixture, run.identity.TurnID, domain.RunUnknown)
				if err := restore("unknown"); !errors.Is(err, domain.PreconditionFailed) {
					t.Fatalf("待核对的输入不可再投 %v", err)
				}
				checkDependencyTask(t, f.fixture, child.ID, domain.TaskStopped, 1)
				checkInput("pending")
			case "confirmed":
				confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
				if _, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
					t.Fatal(err)
				}
				run.outcome <- domain.RunFailed
				awaitWorkspaceMCPWriteState(t, f.fixture, run.identity.TurnID, domain.RunFailed)
				if err := restore("confirmed"); err != nil {
					t.Fatal(err)
				}
				next := f.next(t)
				packet.Inputs = nil
				if err := json.Unmarshal([]byte(next.request.Prompt), &packet); err != nil || len(packet.Inputs) != 0 {
					t.Fatalf("已确认输入被重新投递 %+v %v", packet.Inputs, err)
				}
				checkInput("consumed")
				close(next.release)
				f.waitForSettled(t, next.identity.TurnID)
				checkDependencyTask(t, f.fixture, child.ID, domain.TaskCompleted, 2)
			}
		})
	}
}

func TestTaskDependenciesPausedParent(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	child := createDependencyTask(t, f.fixture, "汇总", f.child.ID, f.task.ID)
	next := createDependencyTask(t, f.fixture, "复核", f.coordinator.ID, child.ID)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause-active")); err != nil {
		t.Fatal(err)
	}
	owner.outcome <- domain.RunAborted
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.PauseState == domain.TaskPaused
	})
	checkDependencyTask(t, f.fixture, f.task.ID, domain.TaskBlocked, 1)
	checkDependencyTask(t, f.fixture, child.ID, domain.TaskWaitingDependencies, 0)
	checkDependencyTask(t, f.fixture, next.ID, domain.TaskWaitingDependencies, 0)
}
