package platform_test

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
)

func closedSubarea(t *testing.T) (fixture, domain.Task, domain.Member, domain.Member, domain.ID) {
	t.Helper()
	f := newFixture(t)
	owner := f.member(t, "导出负责人", domain.Permanent)
	admin := f.member(t, "接话人", domain.Permanent)
	setChatDefault(t, f, admin.ID, "set default")
	task := openSubarea(t, f, "导出字段", owner.ID)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	var reply domain.ID
	waitFor(t, func() bool {
		state, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || state.Status != domain.TaskCompleted {
			return false
		}
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 {
			return false
		}
		reply = runs.Items[0].ReplyMessageID
		return reply != ""
	})
	reopenFixture(t, &f)
	return f, task, owner, admin, reply
}

func TestCompletedWorkDiscussion(t *testing.T) {
	f, task, owner, admin, reply := closedSubarea(t)
	for _, item := range []struct {
		text      string
		recipient domain.ID
		mention   bool
		area      domain.ID
	}{
		{"请问进展怎么样了？", owner.ID, false, task.ID},
		{"修改前的行为是什么", owner.ID, false, task.ID},
		{"请说明为什么要继续修改", owner.ID, false, task.ID},
		{"修改前后有哪些不同", owner.ID, false, task.ID},
		{"不要把日期换成 UTC", owner.ID, false, task.ID},
		{"改动不错，谢谢", owner.ID, false, task.ID},
		{"先讨论怎么继续修改这份表", owner.ID, false, task.ID},
		{"如果继续修改，能解决什么问题？", owner.ID, false, task.ID},
		{"@接话人 Review 一下刚才的修改", admin.ID, true, task.ID},
		{"@接话人 我没让你接手，只想听听意见", admin.ID, true, task.ID},
		{"@接话人 上次是你接手的，讲讲结果", admin.ID, true, task.ID},
		{"@接话人 你接手过这项工作，讲讲结果", admin.ID, true, task.ID},
		{"“继续修改导出字段”只是个示例", owner.ID, false, task.ID},
		{"不要继续修改导出字段", owner.ID, false, task.ID},
		{"继续看看", owner.ID, false, task.ID},
		{"原任务结果如何？", admin.ID, false, ""},
	} {
		in := domain.MessageInput{SubareaID: item.area, ReplyToMessageID: reply, Content: item.text}
		if item.mention {
			in.RecipientMemberIDs = []domain.ID{item.recipient}
		}
		msg := f.routedMessage(t, in, key(item.text), fixtureRouteSpec{})
		if msg.Decision != nil || msg.Task != nil || len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != item.recipient || msg.Message.SubareaID != item.area {
			t.Fatalf("讨论投递错误 %q %+v", item.text, msg.Message.Route)
		}
	}
	closed, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(closed.Items) != 1 || closed.Items[0].Status != domain.TaskCompleted || closed.Items[0].AssigneeMemberID != owner.ID {
		t.Fatalf("讨论改变了任务 %+v %v", closed, err)
	}
	foreign := sliceChannel(t, f, true)
	if _, err := f.s.SendMessage(f.ctx, foreign.scope, domain.MessageInput{Content: "跨项目", SubareaID: task.ID, ReplyToMessageID: reply}, key("wrong")); !errors.Is(err, domain.NotFound) {
		t.Fatalf("跨项目引用未被拒绝 %v", err)
	}
}

func TestCompletedWorkUnavailableOwner(t *testing.T) {
	f, task, owner, admin, _ := closedSubarea(t)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, owner.ID, key("leave")); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"请解释旧结果", "继续修改导出字段"} {
		in := domain.MessageInput{SubareaID: task.ID, Content: text}
		msg := f.routedMessage(t, in, key(text), fixtureRouteSpec{})
		if msg.Message.Route.Status != domain.MessageRouteUnavailable || msg.Message.Route.Detail == "" || msg.Message.Content != text || len(msg.Deliveries) != 0 {
			t.Fatalf("失效后未保留输入或另行派工 %+v", msg.Message.Route)
		}
	}
	got, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || got.AssigneeMemberID != owner.ID || got.Status != domain.TaskCompleted {
		t.Fatalf("原负责人被替换 %+v %v", got, err)
	}
	in := domain.MessageInput{SubareaID: task.ID, Content: "@接话人 请接手修改导出字段", RecipientMemberIDs: []domain.ID{admin.ID}}
	msg := f.routedMessage(t, in, key("handover"), fixtureRouteSpec{})
	got, err = f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || got.AssigneeMemberID != admin.ID || got.Status != domain.TaskQueued {
		t.Fatalf("明确交接后未由指定成员续做 %s %v", got.Status, err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].WorkerMemberID != admin.ID || inputs.Items[0].SourceMessageID != msg.Message.ID {
		t.Fatalf("交接应只投递本次原话 %+v %v", inputs, err)
	}
}

func TestCompletedWorkDirectContinuation(t *testing.T) {
	f, task, owner, _, _ := closedSubarea(t)
	restricted := owner.MemberInput
	restricted.Tools = []domain.ToolName{domain.ToolSendMessage}
	if _, err := f.s.SaveMember(f.ctx, f.scope, owner.ID, restricted, key("restrict-owner")); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{SubareaID: task.ID, Content: "继续修改导出字段，给日期列加上时区"}
	msg := f.routedMessage(t, in, key("resume"), fixtureRouteSpec{})
	if msg.Decision != nil || msg.Message.Route.Status != domain.MessageRouteResolved {
		t.Fatalf("续做没有送达 %+v", msg.Message.Route)
	}
	again := f.message(t, in, key("resume"))
	if again.Message.ID != msg.Message.ID {
		t.Fatal("续做重复入队")
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].ID != task.ID || tasks.Items[0].AssigneeMemberID != owner.ID || tasks.Items[0].Status != domain.TaskQueued {
		t.Fatalf("原子区未恢复 %+v %v", tasks, err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != msg.Message.ID || inputs.Items[0].Content != in.Content {
		t.Fatalf("续做没有沿用原话 %+v %v", inputs, err)
	}
	state := func(want string) {
		t.Helper()
		history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: msg.Message.ID})
		if err != nil || len(history.Items) != 1 || history.Items[0].Route == nil || history.Items[0].Route.WorkInputState != want {
			t.Fatalf("追加状态应为 %q %+v %v", want, history, err)
		}
	}
	state("queued")
	run := startOfflineTask(t, f, task.ID)
	state("received")
	input := domain.ToolConfirmWorkInputArgs{ToolWrite: domain.ToolWrite{IdempotencyKey: "confirm"}, WorkInputID: inputs.Items[0].ID}
	if _, err := policyMCP[domain.TaskWorkInput](t, libraryAPI(t, f), run.request.MCPToken, domain.ToolConfirmWorkInput, input); err != nil {
		t.Fatal(err)
	}
	state("processed")
}

func TestSubareaReferenceCreatesIndependentEntry(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	old := openSubarea(t, f, "旧订单", owner.ID)
	input := domain.SubareaInput{TaskInput: domain.TaskInput{Title: "新统计", AssigneeMemberID: owner.ID},
		References: []domain.MessageReference{{Kind: "task", TaskID: old.ID}}}
	got := libraryResponse[domain.Task](t, libraryRequest(t, libraryAPI(t, f), "POST", subareaPath(f)+"/subareas", "second", "", input), 201)
	if got.ID == old.ID {
		t.Fatal("引用变成原任务")
	}
	main := domain.ID("")
	entries, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &main})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, msg := range entries.Items {
		if msg.TaskID == got.ID && msg.SubareaID == "" && msg.SourceKind == domain.SourcePlatform {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("主频道应有一条入口，得到 %d", n)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &got.ID})
	if err != nil || len(history.Items) != 1 || len(history.Items[0].References) != 1 || history.Items[0].References[0].TaskID != old.ID || history.Items[0].SubareaID != got.ID {
		t.Fatalf("创建时引用错误 %+v %v", history, err)
	}
}

func TestActiveWorkMentionHandover(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "小李", domain.Permanent)
	guest := f.member(t, "小陈", domain.Permanent)
	task := openSubarea(t, f, "导出字段", owner.ID)
	in := domain.MessageInput{SubareaID: task.ID, Content: "@小陈 请接手修改导出字段", RecipientMemberIDs: []domain.ID{guest.ID}}
	msg := f.routedMessage(t, in, key("handover"), fixtureRouteSpec{})
	if msg.Decision == nil || msg.Decision.Kind != domain.HandoverDecision || msg.Decision.TaskID != task.ID {
		t.Fatalf("活跃子区未请求确认交接 %+v", msg.Message.Route)
	}
	got, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || got.AssigneeMemberID != owner.ID {
		t.Fatalf("确认前更换了负责人 %v", err)
	}
}

func TestCompletedWorkExplicitHandover(t *testing.T) {
	f, task, owner, admin, _ := closedSubarea(t)
	msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: "@接话人 请你接管并继续修改导出字段", RecipientMemberIDs: []domain.ID{admin.ID}}, key("takeover"), fixtureRouteSpec{})
	got, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || msg.Message.Route.Status != domain.MessageRouteResolved || got.Assignment == nil || got.AssigneeMemberID != admin.ID || got.Assignment.MemberID != admin.ID {
		t.Fatalf("明确指定的接手人未收到续做 %+v %v %v", msg.Message.Route, got.AssigneeMemberID, err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].WorkerMemberID == owner.ID || inputs.Items[0].SourceMessageID != msg.Message.ID {
		t.Fatalf("交接投递错误 %+v %v", inputs, err)
	}
}

func TestSubareaChangeWithProgressNoun(t *testing.T) {
	f, task, owner, _, _ := closedSubarea(t)
	for i, text := range []string{"修改进度条颜色", "保留金额列并显示两位小数"} {
		msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: text}, key(text), fixtureRouteSpec{})
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(inputs.Items) != i+1 || inputs.Items[0].SourceMessageID != msg.Message.ID || inputs.Items[0].WorkerMemberID != owner.ID {
			t.Fatalf("%q 未交给原负责人 %+v %v", text, inputs, err)
		}
	}
}

func TestSubareaOwnerAppendUsesOriginalMessage(t *testing.T) {
	f, task, owner, _, _ := closedSubarea(t)
	text := "小数点后应该是两位"
	msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: text}, key(text), fixtureRouteSpec{})
	run := startOfflineTask(t, f, "")
	for _, k := range []string{"append", "retry"} {
		got, err := policyMCP[domain.Task](t, libraryAPI(t, f), run.request.MCPToken, domain.ToolCoordinateTask, domain.ToolCoordinateTaskInput{
			ToolWrite: domain.ToolWrite{IdempotencyKey: k}, Action: "append", TaskID: task.ID, SourceMessageID: msg.Message.ID,
		})
		if err != nil || got.ID != task.ID {
			t.Fatalf("负责人追加失败 %+v %v", got, err)
		}
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].SourceMessageID != msg.Message.ID || inputs.Items[0].WorkerMemberID != owner.ID {
		t.Fatalf("原话应只投递执行一次 %+v %v", inputs, err)
	}
	history, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{SubareaID: &task.ID})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range history.Items {
		if m.Content == text {
			count++
			if m.ID != msg.Message.ID || m.Route == nil || m.Route.WorkInputState == "" || len(m.Route.RecipientMemberIDs) != 1 || m.Route.RecipientMemberIDs[0] != owner.ID {
				t.Fatalf("原话位置、收件人或回执错误 %+v", m.Route)
			}
		}
	}
	if count != 1 {
		t.Fatalf("子区原话出现 %d 次", count)
	}
}

func TestSubareaManualSyncReusesAutomaticInput(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	task := openSubarea(t, f, "修导出", owner.ID)
	for i, text := range []string{"继续修改导出", "补充约束：保留金额列"} {
		msg := f.routedMessage(t, domain.MessageInput{TaskID: task.ID, Content: text}, key(text), fixtureRouteSpec{})
		synced, err := f.s.SyncMessage(f.ctx, f.scope, msg.Message.ID, domain.SyncMessageInput{TaskID: task.ID}, key("sync"+text))
		if err != nil || synced.SourceMessageID != msg.Message.ID {
			t.Fatalf("同步未沿用原话 %+v %v", synced, err)
		}
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(inputs.Items) != i+1 || inputs.Items[0].ID != synced.ID {
			t.Fatalf("自动追加和手动同步产生重复输入 %+v %v", inputs, err)
		}
	}
}

func TestSubareaDiscussionCannotBecomeWork(t *testing.T) {
	for _, text := range []string{"修改前的行为是什么", "谢谢，供参考", "继续修到哪了", "请 Review 一下这份修改", "先讨论怎么改"} {
		t.Run(text, func(t *testing.T) {
			f, task, _, _, _ := closedSubarea(t)
			msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: text}, key("question"), fixtureRouteSpec{})
			run := startOfflineTask(t, f, "")
			_, err := policyMCP[domain.Task](t, libraryAPI(t, f), run.request.MCPToken, domain.ToolCoordinateTask, domain.ToolCoordinateTaskInput{
				ToolWrite: domain.ToolWrite{IdempotencyKey: "append"}, Action: "append", TaskID: task.ID, SourceMessageID: msg.Message.ID,
			})
			if !errors.Is(err, domain.Forbidden) {
				t.Fatalf("负责人不能把讨论转为执行 %v", err)
			}
			got, err := f.s.Task(f.ctx, f.scope, task.ID)
			if err != nil || got.Status != domain.TaskCompleted {
				t.Fatalf("工具调用重开了任务 %v %v", got.Status, err)
			}
		})
	}
}

func TestSubareaAutomaticInputReusesEarlierSync(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	task := openSubarea(t, f, "修导出", owner.ID)
	msg := f.message(t, domain.MessageInput{TaskID: task.ID, Content: "继续修改导出"}, key("send"))
	synced, err := f.s.SyncMessage(f.ctx, f.scope, msg.Message.ID, domain.SyncMessageInput{TaskID: task.ID}, key("sync"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.completeFixtureRoute(f.ctx, msg); err != nil {
		t.Fatal(err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 1 || inputs.Items[0].ID != synced.ID {
		t.Fatalf("先同步后路由产生重复输入 %+v %v", inputs, err)
	}
}
