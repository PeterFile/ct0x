package platform_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestTaskDependenciesHTTP(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	root := channelAPI(f.scope)
	owner := f.member(t, "负责人", domain.Permanent)
	create := func(path, title string, parents []domain.ID) domain.Task {
		t.Helper()
		var result domain.Task
		sliceRequest(t, h, "POST", root+path, map[string]any{
			"title": title, "assignee_member_id": owner.ID, "depends_on": parents,
		}, title, 201, &result)
		return result
	}
	a := create("/tasks", "A", nil)
	b := create("/subareas", "B", []domain.ID{a.ID})
	c := create("/tasks", "C", []domain.ID{b.ID})
	if b.Status != domain.TaskWaitingDependencies || c.Status != domain.TaskWaitingDependencies {
		t.Fatalf("创建回执缺失等待状态 %s %s", b.Status, c.Status)
	}
	edit := func(id domain.ID, from, to []domain.ID, k string, status int) {
		t.Helper()
		sliceRequest(t, h, "PUT", root+"/tasks/"+string(id)+"/dependencies", map[string]any{
			"expected": from, "depends_on": to,
		}, k, status, nil)
	}
	edit(a.ID, []domain.ID{}, []domain.ID{a.ID}, "self", 400)
	edit(a.ID, []domain.ID{}, []domain.ID{c.ID}, "cycle", 400)
	edit(b.ID, []domain.ID{a.ID}, []domain.ID{a.ID, a.ID}, "duplicate", 400)
	other := sliceChannel(t, f, false)
	foreign := sliceTask(t, h, other, "other")
	edit(b.ID, []domain.ID{a.ID}, []domain.ID{foreign.ID}, "cross", 400)
	edit(c.ID, []domain.ID{b.ID}, []domain.ID{a.ID, b.ID}, "both", 200)
	edit(c.ID, []domain.ID{b.ID}, []domain.ID{}, "stale", 409)
	var graph struct {
		Nodes []struct {
			ID       domain.ID
			Parents  []domain.ID `json:"depends_on"`
			Editable bool
		}
	}
	sliceRequest(t, h, "GET", root+"/task-graph", nil, "", 200, &graph)
	if len(graph.Nodes) != 3 {
		t.Fatalf("图范围不正确 %+v", graph)
	}
	expected := map[domain.ID][]domain.ID{a.ID: {}, b.ID: {a.ID}, c.ID: {a.ID, b.ID}}
	for _, node := range graph.Nodes {
		want, ok := expected[node.ID]
		slices.Sort(want)
		slices.Sort(node.Parents)
		if !ok || !node.Editable || node.Parents == nil || !slices.Equal(node.Parents, want) {
			t.Fatalf("节点依赖错误 %+v", node)
		}
	}
	edit(c.ID, []domain.ID{a.ID, b.ID}, []domain.ID{}, "remove", 200)
	state, err := f.s.Task(f.ctx, f.scope, c.ID)
	if err != nil || state.Status != domain.TaskQueued {
		t.Fatalf("移除前置后仍未排队 %s %v", state.Status, err)
	}
}

func createDependencyTask(t *testing.T, f fixture, title string, owner domain.ID, parents ...domain.ID) domain.Task {
	t.Helper()
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: title, AssigneeMemberID: owner, DependsOn: parents}, key("create-"+title))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func checkDependencyTask(t *testing.T, f fixture, id domain.ID, status domain.TaskStatus, attempts int) domain.TaskDetails {
	t.Helper()
	detail, err := f.s.Task(f.ctx, f.scope, id)
	if err != nil || detail.Status != status {
		t.Fatalf("任务 %s 状态为 %s，期望 %s，错误 %v", id, detail.Status, status, err)
	}
	got, err := f.s.Attempts(f.ctx, f.scope, id, domain.PageQuery{})
	if err != nil || len(got.Items) != attempts {
		t.Fatalf("任务 %s 执行 %d 次，期望 %d 次，错误 %v", id, len(got.Items), attempts, err)
	}
	return detail
}

func TestTaskDependenciesJoin(t *testing.T) {
	for _, order := range []string{"left", "right", "concurrent"} {
		t.Run(order, func(t *testing.T) {
			f := newFixture(t)
			left := f.member(t, "发货统计员", domain.Permanent)
			right := f.member(t, "退货统计员", domain.Permanent)
			a := createDependencyTask(t, f, "核对发货", left.ID)
			b := createDependencyTask(t, f, "核对退货", right.ID)
			c := createDependencyTask(t, f, "汇总周报", left.ID, a.ID, b.ID)
			d := createDependencyTask(t, f, "校对周报", right.ID, c.ID)
			ready := budgetedDiscussionProvider(f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			next := func() budgetedDiscussionRun {
				t.Helper()
				select {
				case r := <-ready:
					return r
				case <-time.After(8 * time.Second):
					t.Fatal("负责人未收到任务")
					return budgetedDiscussionRun{}
				}
			}
			one, two := next(), next()
			if one.id.TaskID == b.ID {
				one, two = two, one
			}
			if one.id.TaskID != a.ID || two.id.TaskID != b.ID {
				t.Fatalf("前置未并行启动 %v %v", one.id.TaskID, two.id.TaskID)
			}
			if _, err := f.s.StartAttempt(f.ctx, f.scope, c.ID, domain.AttemptInput{}, key("bypass")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("手工启动可绕过前置 %v", err)
			}
			summaries := map[domain.ID]string{a.ID: "发货 427 箱", b.ID: "退货 35 箱"}
			if order == "right" {
				one, two = two, one
			}
			if order == "concurrent" {
				var finish sync.WaitGroup
				for _, run := range []budgetedDiscussionRun{one, two} {
					finish.Go(func() { run.finish <- summaries[run.id.TaskID] })
				}
				finish.Wait()
			} else {
				one.finish <- summaries[one.id.TaskID]
				awaitWorkspaceMCPWriteState(t, f, one.id.TurnID, domain.RunSucceeded)
				checkDependencyTask(t, f, one.id.TaskID, domain.TaskCompleted, 1)
				checkDependencyTask(t, f, c.ID, domain.TaskWaitingDependencies, 0)
				checkDependencyTask(t, f, d.ID, domain.TaskWaitingDependencies, 0)
				two.finish <- summaries[two.id.TaskID]
			}
			merge := next()
			if merge.id.TaskID != c.ID {
				t.Fatalf("错误的汇合任务 %s", merge.id.TaskID)
			}
			var packet struct {
				Results []domain.TaskDependencyResult `json:"task_dependencies"`
			}
			if err := json.Unmarshal([]byte(merge.request.Prompt), &packet); err != nil || len(packet.Results) != 2 {
				t.Fatalf("汇合任务没有两份结论 %v %v", packet.Results, err)
			}
			for _, result := range packet.Results {
				if result.Summary != summaries[result.TaskID] || result.SourceMessageID == "" || result.AttemptID == "" {
					t.Fatalf("上游结论与实际结果不符 %+v", result)
				}
				delete(summaries, result.TaskID)
			}
			if len(summaries) != 0 || strings.Contains(merge.request.SystemPrompt, "发货 427 箱") || strings.Contains(merge.request.SystemPrompt, "退货 35 箱") {
				t.Fatalf("未能隔离上游结论 %v", summaries)
			}
			checkDependencyTask(t, f, d.ID, domain.TaskWaitingDependencies, 0)
			merge.finish <- "净发货 392 箱"
			review := next()
			if review.id.TaskID != d.ID || !strings.Contains(review.request.Prompt, "净发货 392 箱") {
				t.Fatal("多级任务未收到汇总结论")
			}
			review.finish <- "已校对"
			awaitWorkspaceMCPWriteState(t, f, review.id.TurnID, domain.RunSucceeded)
			reopenFixture(t, &f)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			checkDependencyTask(t, f, c.ID, domain.TaskCompleted, 1)
			checkDependencyTask(t, f, d.ID, domain.TaskCompleted, 1)
			if calls := len(f.p.runs); calls != 4 {
				t.Fatalf("提供方实际调用 %d 次，期望 4 次", calls)
			}
		})
	}
}

func TestTaskDependenciesFailureRestoreAndReopen(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	b := createDependencyTask(t, f.fixture, "周报", f.child.ID, f.task.ID)
	c := createDependencyTask(t, f.fixture, "校对", f.coordinator.ID, b.ID)
	owner.outcome <- domain.RunFailed
	awaitWorkspaceMCPWriteState(t, f.fixture, owner.identity.TurnID, domain.RunFailed)
	checkDependencyTask(t, f.fixture, b.ID, domain.TaskDependencyFailed, 0)
	checkDependencyTask(t, f.fixture, c.ID, domain.TaskDependencyFailed, 0)
	restore := domain.RestoreTaskInput{ActiveAttemptID: owner.identity.AttemptID}
	var restored domain.Task
	sliceRequest(t, f.server.Handler, "POST", f.path()+"/restore", restore, "restore", 200, &restored)
	if restored.Status != domain.TaskQueued || restored.ActiveAttemptID == owner.identity.AttemptID {
		t.Fatalf("恢复后返回的状态不正确 %s", restored.Status)
	}
	sliceRequest(t, f.server.Handler, "POST", f.path()+"/restore", restore, "duplicate", 409, nil)
	retry := f.next(t)
	if retry.identity.TaskID != f.task.ID {
		t.Fatal("前置失败后启动了下游")
	}
	checkDependencyTask(t, f.fixture, b.ID, domain.TaskWaitingDependencies, 0)
	close(retry.release)
	middle := f.next(t)
	close(middle.release)
	last := f.next(t)
	if middle.identity.TaskID != b.ID || last.identity.TaskID != c.ID {
		t.Fatal("恢复前置后，启动顺序错误")
	}
	input, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "补充核对一组样本"}, key("reopen"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddWorkInput(f.ctx, f.scope, f.task.ID, domain.WorkInput{Content: "补充核对一组样本"}, key("reopen")); err != nil {
		t.Fatal(err)
	}
	reopened := f.next(t)
	if reopened.identity.TaskID != f.task.ID {
		t.Fatal("未重新打开原任务")
	}
	checkWarnings := func() {
		t.Helper()
		for _, detail := range []domain.TaskDetails{checkDependencyTask(t, f.fixture, b.ID, domain.TaskCompleted, 1), checkDependencyTask(t, f.fixture, c.ID, domain.TaskRunning, 1)} {
			if len(detail.Warnings) != 1 || detail.Warnings[0].TaskID != f.task.ID || detail.Warnings[0].AttemptID != retry.identity.AttemptID {
				t.Fatalf("下游 %s 未提示已使用旧结果 %+v", detail.ID, detail.Warnings)
			}
			history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &detail.ID})
			if err != nil {
				t.Fatal(err)
			}
			notices := 0
			for _, message := range history.Items {
				if message.SourceKind == domain.SourcePlatform && strings.Contains(message.Content, "上游任务「"+f.task.Title+"」已重开") {
					notices++
				}
			}
			if notices != 1 {
				t.Fatalf("下游 %s 收到 %d 条重开通知", detail.ID, notices)
			}
		}
	}
	checkWarnings()
	confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
	if _, err := f.s.CallMemberTool(f.ctx, reopened.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
		t.Fatal(err)
	}
	close(reopened.release)
	f.waitForSettled(t, reopened.identity.TurnID)
	checkWarnings()
	close(last.release)
	f.waitForSettled(t, last.identity.TurnID)
	reopenFixture(t, &f.fixture)
	if len(checkDependencyTask(t, f.fixture, c.ID, domain.TaskCompleted, 1).Warnings) != 1 {
		t.Fatal("重启后丢失重开提示")
	}
}

func TestTaskDependenciesCancellationBeforeStart(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "原负责人", domain.Permanent)
	a := createDependencyTask(t, f, "核对", owner.ID)
	b := createDependencyTask(t, f, "总结", owner.ID, a.ID)
	stopped, err := f.s.CancelTask(f.ctx, f.scope, a.ID, "暂时不再核对", key("stop"))
	if err != nil {
		t.Fatal(err)
	}
	reopenFixture(t, &f)
	checkDependencyTask(t, f, b.ID, domain.TaskDependencyFailed, 0)
	h := sliceRoutes(t, f)
	path := channelAPI(f.scope) + "/tasks/" + string(a.ID) + "/restore"
	input := domain.RestoreTaskInput{CancelledAt: stopped.CancelledAt}
	for range 2 {
		sliceRequest(t, h, "POST", path, input, "restart", 200, nil)
	}
	sliceRequest(t, h, "POST", path, input, "stale", 409, nil)
	restored := checkDependencyTask(t, f, a.ID, domain.TaskQueued, 0)
	if restored.Mandate == nil || restored.Mandate.AuthorityGeneration != 2 || restored.CancelledAt != nil {
		t.Fatal("恢复未建立新授权")
	}
	checkDependencyTask(t, f, b.ID, domain.TaskWaitingDependencies, 0)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		got, err := f.s.Task(f.ctx, f.scope, b.ID)
		return err == nil && got.Status == domain.TaskCompleted
	})
	checkDependencyTask(t, f, a.ID, domain.TaskCompleted, 1)
	checkDependencyTask(t, f, b.ID, domain.TaskCompleted, 1)
}

func TestTaskDependenciesConcurrentCycle(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "核对员", domain.Permanent)
	a := createDependencyTask(t, f, "核对前半", owner.ID)
	b := createDependencyTask(t, f, "核对后半", owner.ID)
	var group sync.WaitGroup
	var errs [2]error
	for i, pair := range [][2]domain.ID{{a.ID, b.ID}, {b.ID, a.ID}} {
		group.Go(func() {
			_, errs[i] = f.s.SetTaskDependencies(f.ctx, f.scope, pair[0], domain.TaskDependencyInput{Expected: []domain.ID{}, DependsOn: []domain.ID{pair[1]}}, key(string(pair[0])))
		})
	}
	group.Wait()
	if errs[1] == nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	if errs[0] != nil || !errors.Is(errs[1], domain.Invalid) {
		t.Fatalf("并发成环时的保存结果 %v", errs)
	}
}

func TestTaskDependenciesNewConstraintAndQueuedSupplement(t *testing.T) {
	for label, constraint := range map[string]string{"supplement": "", "new_assignment": "只使用已核实的结果"} {
		t.Run(label, func(t *testing.T) {
			f := collaborationSetup(t, false)
			source := f.next(t)
			downstream := createDependencyTask(t, f.fixture, "复核", f.child.ID, f.task.ID)
			input, err := f.s.AddWorkInput(f.ctx, f.scope, downstream.ID, domain.WorkInput{Content: "复核后标注日期", Constraint: constraint}, key("supplement"))
			if err != nil {
				t.Fatal(err)
			}
			free := createDependencyTask(t, f.fixture, "独立工作", f.coordinator.ID)
			ready := f.next(t)
			if ready.identity.TaskID != free.ID {
				t.Fatal("任务补充绕过了尚未满足的前置")
			}
			if _, err := f.s.SetTaskDependencies(f.ctx, f.scope, free.ID, domain.TaskDependencyInput{
				Expected: []domain.ID{}, DependsOn: []domain.ID{downstream.ID},
			}, key("after-start")); !errors.Is(err, domain.PreconditionFailed) {
				t.Fatalf("运行时修改前置未被拒绝 %v", err)
			}
			close(ready.release)
			f.waitForSettled(t, ready.identity.TurnID)
			checkDependencyTask(t, f.fixture, downstream.ID, domain.TaskWaitingDependencies, 0)
			close(source.release)
			current := f.next(t)
			if current.identity.TaskID != downstream.ID || !strings.Contains(current.request.Prompt, string(input.ID)) {
				t.Fatal("开始任务时丢失了补充")
			}
			confirm := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: input.ID}
			if _, err := f.s.CallMemberTool(f.ctx, current.identity, domain.MemberCall{Name: domain.ToolConfirmWorkInput, Input: confirm, PayloadSHA256: key("confirm").PayloadSHA256}); err != nil {
				t.Fatal(err)
			}
			close(current.release)
			f.waitForSettled(t, current.identity.TurnID)
			checkDependencyTask(t, f.fixture, downstream.ID, domain.TaskCompleted, 1)
		})
	}
}

func TestTaskDependenciesQueue(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "值班员", domain.Permanent)
	paused := createDependencyTask(t, f, "暂停项", owner.ID)
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, paused.ID, true, key("pause")); err != nil {
		t.Fatal(err)
	}
	waiting := createDependencyTask(t, f, "等待汇总", owner.ID, paused.ID)
	ready := createDependencyTask(t, f, "独立处理", owner.ID)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(1, domain.Wakeup{})
		if err != nil {
			return err
		}
		if len(queue) != 1 || queue[0].TaskID != ready.ID {
			t.Fatalf("等待的任务占用了可执行任务的分页位置 %+v", queue)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkDependencyTask(t, f, paused.ID, domain.TaskBlocked, 0)
	checkDependencyTask(t, f, waiting.ID, domain.TaskWaitingDependencies, 0)

}

func TestTaskDependenciesUnknownCancellation(t *testing.T) {
	active := collaborationSetup(t, false)
	run := active.next(t)
	run.outcome <- domain.RunUnknown
	awaitWorkspaceMCPWriteState(t, active.fixture, run.identity.TurnID, domain.RunUnknown)
	stopped, err := active.s.CancelTask(active.ctx, active.scope, active.task.ID, "结果需核对", key("cancel-unknown"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = active.s.RestoreTask(active.ctx, active.scope, stopped.ID, domain.RestoreTaskInput{CancelledAt: stopped.CancelledAt}, key("restore-unknown"))
	if !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("待核对的运行不可重新执行 %v", err)
	}
	checkDependencyTask(t, active.fixture, active.task.ID, domain.TaskStopped, 1)
}
