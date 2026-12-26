package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func subareaPath(f fixture) string {
	return "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID)
}

func openSubarea(t *testing.T, f fixture, title string, member domain.ID) domain.Task {
	t.Helper()
	body := domain.TaskInput{Title: title, AssigneeMemberID: member}
	api := libraryAPI(t, f)
	start := func() domain.Task {
		return libraryResponse[domain.Task](t, libraryRequest(t, api, "POST", subareaPath(f)+"/subareas", title, "", body), 201)
	}
	first := start()
	if first.ID == "" || first.AssigneeMemberID != member || start().ID != first.ID {
		t.Fatalf("创建重试改变了任务或负责人 %+v", first)
	}
	return first
}

func TestSubareaSelectiveSync(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	visitor := f.member(t, "王", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	first := openSubarea(t, f, "导出订单", owner.ID)
	second := openSubarea(t, f, "统计报表", visitor.ID)
	msg := f.routedMessage(t, domain.MessageInput{Content: "日期采用 UTC"}, key("main"), fixtureRouteSpec{})
	api := libraryAPI(t, f)
	sync := func(k string) domain.TaskWorkInput {
		return libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, "POST", subareaPath(f)+"/messages/"+string(msg.Message.ID)+"/sync", k, "", map[string]domain.ID{"task_id": first.ID}), 200)
	}
	input := sync("sync")
	if input.ID == "" || sync("sync").ID != input.ID || sync("retry").ID != input.ID || input.WorkerMemberID != owner.ID || input.Content != msg.Message.Content {
		t.Fatalf("未将原话准确投递一次 %+v", input)
	}
	for id, want := range map[domain.ID]int{first.ID: 1, second.ID: 0} {
		got, err := f.s.WorkInputs(f.ctx, f.scope, id, domain.PageQuery{})
		if err != nil || len(got.Items) != want {
			t.Fatalf("投递数量 %d，预期 %d %v", len(got.Items), want, err)
		}
	}
}

func TestSubareaPauseKeepsAssignmentAndReport(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	admin := f.member(t, "王", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	task := openSubarea(t, f, "按时区导出", owner.ID)
	api := libraryAPI(t, f)
	control := func(action string) string {
		out := libraryResponse[struct {
			PauseState string `json:"pause_state"`
		}](t, libraryRequest(t, api, "POST", subareaPath(f)+"/tasks/"+string(task.ID)+"/"+action, action, "", struct{}{}), 200)
		return out.PauseState
	}
	if got := control("pause"); got != "paused" {
		t.Fatalf("未开始的工作应已暂停，收到 %q", got)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		pending, err := r.WakeupQueue(10, domain.Wakeup{})
		if len(pending) != 0 {
			t.Errorf("暂停后仍可认领 %+v", pending)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := control("resume"); got != "" {
		t.Fatalf("未恢复 %q", got)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	waitFor(t, func() bool {
		closed, err := f.s.Task(f.ctx, f.scope, task.ID)
		return err == nil && closed.Status == domain.TaskCompleted && closed.AssigneeMemberID == owner.ID
	})
	msgs, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	reports := 0
	for _, m := range msgs.Items {
		if m.SourceKind == domain.SourceMember && m.SenderID == owner.ID && m.TaskID == task.ID && strings.Contains(m.Content, "已完成") {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("主频道短报 %d", reports)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, admin.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Fatalf("短报触发了额外运行 %v %v", runs, err)
	}
}

func TestSubareaOwnerGuestAndInputReceipts(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	visitor := f.member(t, "陈", domain.Permanent)
	setChatDefault(t, f, visitor.ID, "default")
	task := openSubarea(t, f, "改导出", owner.ID)
	body := func(text string, to ...domain.ID) domain.MessageResult {
		in := map[string]any{"subarea_id": task.ID, "content": text, "recipient_member_ids": to}
		if to == nil {
			delete(in, "recipient_member_ids")
		}
		sent := libraryResponse[domain.MessageResult](t, libraryRequest(t, libraryAPI(t, f), "POST", subareaPath(f)+"/messages", key(text).PayloadSHA256, "", in), 201)
		routed, err := f.completeFixtureRoute(f.ctx, sent)
		if err != nil {
			t.Fatal(err)
		}
		return routed
	}
	for _, item := range []struct {
		text   string
		target domain.ID
		to     []domain.ID
	}{
		{"进度怎么样了？", owner.ID, nil},
		{"谢谢，供参考", owner.ID, nil},
		{"请说明为什么要继续修改", owner.ID, nil},
		{"小数点后应该是两位", owner.ID, nil},
		{"修改前的行为是什么", owner.ID, nil},
		{"先讨论怎么拆分", owner.ID, nil},
		{"请帮我评审李的修改", visitor.ID, []domain.ID{visitor.ID}},
		{"@陈 请教一下，继续修复“通知一下”按钮有风险吗", visitor.ID, []domain.ID{visitor.ID}},
		{"@陈 请教一下，继续修复“知会”按钮的风险", visitor.ID, []domain.ID{visitor.ID}},
	} {
		msg := body(item.text, item.to...)
		if len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != item.target {
			t.Fatalf("错误投递 %+v", msg.Message.Route)
		}
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 0 {
		t.Fatalf("讨论触发执行 %v %v", inputs, err)
	}
	msg := body("日期换成UTC")
	inputs, err = f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != msg.Message.ID || inputs.Items[0].WorkerMemberID != owner.ID {
		t.Fatalf("子区追加未送达原负责人 %+v %+v %v", msg.Message.Route, inputs, err)
	}
	for i, text := range []string{"李继续修，@陈 知会一下", "李继续修，@陈 仅通知"} {
		notice := body(text, visitor.ID)
		more, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(more.Items) != i+2 || more.Items[0].SourceMessageID != notice.Message.ID || more.Items[0].WorkerMemberID != owner.ID ||
			len(notice.Deliveries) != 1 || notice.Deliveries[0].RecipientMemberID != visitor.ID {
			t.Fatalf("知会代替了负责人投递 %q %+v %+v %v", text, notice.Deliveries, more, err)
		}
	}
	got, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || got.AssigneeMemberID != owner.ID {
		t.Fatalf("临时发言改变了负责人 %+v %v", got, err)
	}
}

func TestSubareaCompletionReport(t *testing.T) {
	f, task, owner, admin, _ := closedSubarea(t)
	main := domain.ID("")
	msgs, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &main})
	if err != nil {
		t.Fatal(err)
	}
	entries, reports := 0, 0
	for _, m := range msgs.Items {
		if m.TaskID != task.ID {
			continue
		}
		if m.SubareaEntry {
			entries++
		}
		if m.SourceKind == domain.SourceMember && m.SenderID == owner.ID && strings.Contains(m.Content, "已完成") {
			reports++
		}
	}
	if entries != 1 || reports != 1 {
		t.Fatalf("主频道入口 %d，短报 %d", entries, reports)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, admin.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Fatalf("短报触发了额外运行 %v %v", runs, err)
	}
}

func TestSubareaFileReferenceRequiresCurrentSource(t *testing.T) {
	f, old := referenceFixture(t)
	in := domain.SubareaInput{TaskInput: domain.TaskInput{Title: "核对文档"}, References: []domain.MessageReference{{Kind: "file", CopyID: f.scope.ProjectID, Path: "导出链接"}}}
	if _, err := f.s.CreateSubarea(f.ctx, f.scope, in, key("stale-file")); err == nil {
		t.Fatal("接受了链接到隐藏文件的引用")
	}
	in.References = []domain.MessageReference{{Kind: "task", TaskID: old.ID, Revision: old.Revision + 1}}
	if _, err := f.s.CreateSubarea(f.ctx, f.scope, in, key("stale-task")); err == nil {
		t.Fatal("接受了失效的任务修订")
	}
	in.References = []domain.MessageReference{{Kind: "file", CopyID: f.scope.ProjectID, Path: "docs/导出.md", CopyName: "伪造来源"}}
	got, err := f.s.CreateSubarea(f.ctx, f.scope, in, key("file"))
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 2 {
		t.Fatalf("引用校验失败留下了子区 %+v %v", tasks, err)
	}
	msgs, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &got.ID})
	if err != nil || len(msgs.Items) != 1 || len(msgs.Items[0].References) != 1 || msgs.Items[0].References[0].CopyName != "项目原目录" {
		t.Fatalf("来源错误 %+v %v", msgs, err)
	}
}

func TestSubareaPauseNeedsExecutionEvidence(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	admin := f.member(t, "孙", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	var signals atomic.Int32
	var ownerClaim atomic.Value
	f.p.cancelRun = func(providerID string, id domain.ProcessIdentity, claim string) error {
		if providerID != "test" || id != process || claim == "" || claim != ownerClaim.Load() {
			t.Error("暂停未命中任务的当前执行")
		}
		signals.Add(1)
		return nil
	}
	const correction = "订单时间取 UTC"
	corrected := make(chan error, 1)
	task := openSubarea(t, f, "按时区导出", owner.ID)
	api := libraryAPI(t, f)
	var starts atomic.Int32
	started := make(chan struct{})
	finish := make(chan struct{})
	f.p.run = func(ctx context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, Text: "已生成导出"}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at}); err != nil {
			return receipt, err
		}
		who, err := f.s.AuthenticateMember(ctx, r.MCPToken)
		if err != nil {
			return receipt, err
		}
		if who.MemberID == admin.ID {
			in := domain.ToolCoordinateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "pause-request"}, Action: "pause", TaskID: task.ID, Correction: correction}
			_, err = f.s.CallMemberTool(ctx, who, domain.MemberCall{Name: domain.ToolCoordinateTask, Input: in, PayloadSHA256: key("pause-request").PayloadSHA256})
			corrected <- err
			return receipt, err
		}
		if who.MemberID != owner.ID || who.TaskID != task.ID {
			return receipt, domain.Forbidden
		}
		if starts.Add(1) == 1 {
			ownerClaim.Store(r.ClaimToken)
			receipt.State = domain.RunAborted
			close(started)
		} else if count := strings.Count(r.Prompt, correction); count != 1 {
			t.Errorf("负责人恢复时应收到一次纠偏，收到 %d 次", count)
		}
		select {
		case <-finish:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
		end := time.Now().UTC()
		receipt.FinishedAt = &end
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("没有启动负责人")
	}
	f.message(t, domain.MessageInput{Content: "请暂停并提醒负责人核对时区"}, key("request"))
	select {
	case err := <-corrected:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("接话人没有提交纠偏")
	}
	path := subareaPath(f) + "/tasks/" + string(task.ID)
	type state struct {
		PauseState string            `json:"pause_state"`
		Status     domain.TaskStatus `json:"status"`
	}
	got := libraryResponse[state](t, libraryRequest(t, api, "POST", path+"/pause", "pause", "", struct{}{}), 200)
	if got.PauseState != "requested" || got.Status != domain.TaskRunning {
		t.Fatalf("缺少退出凭据时误报已暂停 %+v", got)
	}
	if signals.Load() != 1 {
		t.Fatalf("管理员应中断子区执行一次，实际 %d", signals.Load())
	}
	early := libraryRequest(t, api, "POST", path+"/resume", "early-resume", "", struct{}{})
	if early.Code != 412 || !strings.Contains(early.Body.String(), "请等到子区已暂停后再继续工作") {
		t.Errorf("执行端退出前恢复应被拒绝 %d %s", early.Code, early.Body.String())
	}
	close(finish)
	waitFor(t, func() bool {
		now := libraryResponse[state](t, libraryRequest(t, api, "GET", path, "", "", nil), 200)
		return now.PauseState == "paused" && now.Status != domain.TaskCompleted
	})
	for range 2 {
		got = libraryResponse[state](t, libraryRequest(t, api, "POST", path+"/resume", "resume", "", struct{}{}), 200)
		if got.PauseState != "" {
			t.Fatalf("未恢复工作 %+v", got)
		}
	}
	waitFor(t, func() bool {
		current, err := f.s.Task(f.ctx, f.scope, task.ID)
		return err == nil && current.Status == domain.TaskCompleted && current.AssigneeMemberID == owner.ID
	})
	if starts.Load() != 2 {
		t.Fatalf("暂停后应只接续一次，合计运行 %d 次", starts.Load())
	}
}

func TestSubareaMCPUsesCurrentOriginalOnce(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	admin := f.member(t, "陈", domain.Permanent)
	setChatDefault(t, f, admin.ID, "default")
	task := openSubarea(t, f, "导出项目表", owner.ID)
	api := libraryAPI(t, f)
	path := subareaPath(f) + "/tasks/" + string(task.ID)
	libraryResponse[domain.Task](t, libraryRequest(t, api, "POST", path+"/pause", "pause", "", struct{}{}), 200)
	main := f.routedMessage(t, domain.MessageInput{Content: "日期采用 UTC"}, key("main"), fixtureRouteSpec{})
	run := startOfflineTask(t, f, "")
	call := func(action, key string, msg domain.ID, correction string) (domain.Task, error) {
		return policyMCP[domain.Task](t, api, run.request.MCPToken, "coordinate_task", map[string]any{
			"action": action, "task_id": task.ID, "source_message_id": msg, "correction": correction, "idempotency_key": key,
		})
	}
	if _, err := call("append", "forged", task.ID, ""); err == nil {
		t.Fatal("允许伪造来源")
	}
	if _, err := call("cancel", "stop", main.Message.ID, ""); !errors.Is(err, domain.Forbidden) || !strings.Contains(err.Error(), "action=cancel") {
		t.Fatalf("应明确拒绝协调人取消任务，实际为 %v", err)
	}
	if _, err := call("pause", "correction", main.Message.ID, "日期应按 UTC 保存，请保留原时区说明"); err != nil {
		t.Fatal(err)
	}
	notes, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task.ID})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, note := range notes.Items {
		if note.Content == "日期应按 UTC 保存，请保留原时区说明" && note.SenderID == admin.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("子区纠偏说明出现 %d 次", count)
	}
	for _, id := range []string{"one", "two"} {
		if _, err := call("append", id, main.Message.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(got.Items) != 1 || got.Items[0].Content != main.Message.Content || got.Items[0].WorkerMemberID != owner.ID {
		t.Fatalf("重复追加 %+v %v", got, err)
	}
	source, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: got.Items[0].SourceMessageID})
	if err != nil || len(source.Items) != 1 || source.Items[0].ReplyToMessageID != main.Message.ID {
		t.Fatalf("丢失原话链接 %+v %v", source, err)
	}
}

func TestSubareaSyncRechecksReferenceSources(t *testing.T) {
	f, old := referenceFixture(t)
	task, err := f.s.CreateSubarea(f.ctx, f.scope, domain.SubareaInput{TaskInput: domain.TaskInput{Title: "处理订单"}}, key("area"))
	if err != nil {
		t.Fatal(err)
	}
	refs := []domain.MessageReference{{Kind: "file", CopyID: f.scope.ProjectID, Path: "docs/导出.md"}, {Kind: "task", TaskID: old.ID}}
	send := func(text string) domain.Message {
		return f.routedMessage(t, domain.MessageInput{Content: text, References: refs}, key(text), fixtureRouteSpec{}).Message
	}
	sync := func(msg domain.Message, change string) (domain.TaskWorkInput, error) {
		return f.s.SyncMessage(f.ctx, f.scope, msg.ID, domain.SyncMessageInput{TaskID: task.ID}, key(change))
	}
	first := send("沿用原列顺序")
	input, err := sync(first, "sync")
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: input.SourceMessageID})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("同步消息不可见 %v %v", page, err)
	}
	got := page.Items[0]
	if got.SubareaID != task.ID || got.ReplyToMessageID != first.ID || !slices.Equal(got.References, first.References) {
		t.Fatalf("同步没有保留文件、任务和原话位置 %+v", got)
	}
	second := send("核对时区")
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(project.RootPath, project.RootPath+".previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project.RootPath, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project.RootPath, "docs/导出.md"), []byte("已被替换"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sync(second, "replaced"); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("目录被替换后仍允许同步 %v", err)
	}
	if retry, err := sync(first, "duplicate"); err != nil || retry.ID != input.ID {
		t.Fatalf("已处理的原话应返回之前的回执 %v %v", retry, err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 {
		t.Fatalf("引用失效后新增执行输入 %v %v", inputs, err)
	}
}

func TestLegacyPauseAfterReconciliation(t *testing.T) {
	f := collaborationSetup(t, false)
	run := f.next(t)
	payload, err := json.Marshal(map[string]domain.ID{"assignment_id": run.identity.AssignmentID, "notice_id": ""})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.InsertAudit(domain.AuditEvent{ID: "pause-before-cancel", Scope: f.scope, ActorID: f.coordinator.ID,
			Type: "pause_requested", EntityType: "task_pause", EntityID: f.task.ID, Payload: payload, CreatedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	id := run.identity.AttemptID
	if _, err := f.s.CancelAttempt(f.ctx, f.scope.ProjectID, id, key("stop-after-pause")); err != nil {
		t.Fatal(err)
	}
	run.outcome <- domain.RunUnknown
	waitFor(t, func() bool {
		latest, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
		return err == nil && latest.State == domain.RunUnknown
	})
	if _, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("too-early")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("unexpected early resume: %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	result, err := f.s.ReconcileAttempt(f.ctx, f.scope.ProjectID, id, domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}, key("reconcile"))
	if err != nil || result.Attempt.State != domain.RunAbortedAfterCrash {
		t.Fatalf("reconciliation: %v %s", err, result.Attempt.State)
	}
	current, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || current.PauseState != domain.TaskPaused {
		t.Fatalf("should still be paused: %+v %v", current.Task, err)
	}
	for range 2 {
		resumed, err := f.s.SetTaskPause(f.ctx, f.scope, f.task.ID, false, key("explicit-resume"))
		if err != nil || resumed.Status != domain.TaskQueued {
			t.Fatalf("resume: %s %v", resumed.Status, err)
		}
	}
	next := f.next(t)
	defer close(next.release)
	if next.identity.TurnID == run.identity.TurnID || next.identity.MemberID != run.identity.MemberID || next.identity.AssignmentID != run.identity.AssignmentID {
		t.Fatal("恢复没有沿用原分派")
	}
}
