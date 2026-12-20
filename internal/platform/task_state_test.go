package platform_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTaskStateTracksAnswersAndCompletion(t *testing.T) {
	f := collaborationSetupWithWait(t, false, "", time.Minute)
	owner := f.next(t)
	assertState := func(want domain.TaskStatus) {
		t.Helper()
		detail := response[domain.TaskDetails](t, f.request("GET", f.path(), "", "", ""), http.StatusOK)
		list := response[domain.Page[domain.Task]](t, f.request("GET", channelAPI(f.scope)+"/tasks", "", "", ""), http.StatusOK)
		if detail.Status != want || detail.Startable || len(list.Items) != 1 || list.Items[0].ID != detail.ID || list.Items[0].Status != want {
			t.Fatalf("详情状态 %s，可启动 %t，列表 %+v，期望 %s", detail.Status, detail.Startable, list.Items, want)
		}
		work, err := f.s.MemberWork(f.ctx, f.scope, f.owner.ID, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range work.Items {
			if item.Kind == "task" && item.ID == f.task.ID {
				if item.State != string(want) {
					t.Fatalf("成员工作状态 %s，期望 %s", item.State, want)
				}
				return
			}
		}
		t.Fatal("成员面板未列出本人任务")
	}
	assertState(domain.TaskRunning)
	q := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "继续导出吗？", "continue-export")
	assertState(domain.TaskWaitingAnswer)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	assertState(domain.TaskWaitingAnswer)
	if _, err := f.s.AnswerDecision(f.ctx, q.ID, domain.AnswerInput{Version: q.Version, Text: "继续"}, key("yes")); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	assertState(domain.TaskRunning)
	close(next.release)
	f.waitForSettled(t, next.identity.TurnID)
	assertState(domain.TaskCompleted)
	chat := teamChat(t, f, "刚才的工作进展如何？")
	defer close(chat.release)
	var prompt struct {
		Board []struct {
			ID     domain.ID         `json:"id"`
			Status domain.TaskStatus `json:"status"`
		} `json:"task_board"`
	}
	if err := json.Unmarshal([]byte(chat.request.Prompt), &prompt); err != nil {
		t.Fatal(err)
	}
	if len(prompt.Board) != 1 || prompt.Board[0].ID != f.task.ID || prompt.Board[0].Status != domain.TaskCompleted {
		t.Fatalf("聊天上下文未显示已完成的原任务，得到 %+v", prompt.Board)
	}
}

func TestTaskStateCreateAndStopReplay(t *testing.T) {
	f := newFixture(t)
	const title = "核对模板"
	input := domain.TaskInput{Title: title}
	task, err := f.s.CreateTask(f.ctx, f.scope, input, key("register"))
	if err != nil || task.Status != domain.TaskQueued {
		t.Fatalf("创建任务状态 %s，%v", task.Status, err)
	}
	for i := 0; i < 2; i++ {
		stopped, err := f.s.CancelTask(f.ctx, f.scope, task.ID, "停止核对", key("stop"))
		if err != nil || stopped.Status != domain.TaskStopped || stopped.CancelledAt == nil {
			t.Fatalf("停止回执 %d，状态 %s，%v", i, stopped.Status, err)
		}
	}
	replayed, err := f.s.CreateTask(f.ctx, f.scope, input, key("register"))
	if err != nil || replayed.ID != task.ID || replayed.Status != domain.TaskQueued {
		t.Fatalf("重放丢失了原始创建回执 %s，%v", replayed.Status, err)
	}
	current, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || current.Status != domain.TaskStopped || current.Startable {
		t.Fatalf("当前任务状态 %s，%v", current.Status, err)
	}
}

func TestTaskStateFailureAndReconciliation(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	owner.outcome <- domain.RunUnknown
	awaitWorkspaceMCPWriteState(t, f.fixture, owner.identity.TurnID, domain.RunUnknown)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskBlocked || task.Startable {
		t.Fatalf("未知执行状态 %s，%v", task.Status, err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	input := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, owner.identity.AttemptID, input, key("reconcile")); err != nil {
		t.Fatal(err)
	}
	task, err = f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.Status != domain.TaskFailed || !task.Startable {
		t.Fatalf("失败对账状态 %s，可启动 %t，%v", task.Status, task.Startable, err)
	}
}

func TestChatBoardReportsPendingAndConfirmedPause(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, true, key("pause-active")); err != nil {
		t.Fatal(err)
	}
	check := func(state domain.TaskPauseState) {
		t.Helper()
		chat := teamChat(t, f, "进度 "+string(state))
		turn := readTurn(t, chat.request)
		var snapshot struct {
			Board []domain.Task `json:"task_board"`
		}
		if err := json.Unmarshal([]byte(chat.request.Prompt), &snapshot); err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Board) != 1 || snapshot.Board[0].PauseState != state || snapshot.Board[0].ID != f.task.ID ||
			!strings.Contains(turn.Instructions, "A chat reply cannot stop a separate task") {
			t.Fatalf("缺少本轮暂停依据：%+v", snapshot.Board)
		}
		close(chat.release)
		f.waitForSettled(t, chat.identity.TurnID)
	}
	check(domain.TaskPauseRequested)
	owner.outcome <- domain.RunAborted
	waitFor(t, func() bool {
		task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
		return err == nil && task.PauseState == domain.TaskPaused
	})
	check(domain.TaskPaused)
}
