package platform_test

import (
	"errors"
	"strings"
	"testing"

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
	notice := body("李继续修，@陈 知会一下", visitor.ID)
	more, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
	if err != nil || len(more.Items) != 2 || more.Items[0].SourceMessageID != notice.Message.ID || more.Items[0].WorkerMemberID != owner.ID ||
		len(notice.Deliveries) != 1 || notice.Deliveries[0].RecipientMemberID != visitor.ID {
		t.Fatalf("知会代替了负责人投递 %+v %+v %v", notice.Deliveries, more, err)
	}
	got, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || got.AssigneeMemberID != owner.ID {
		t.Fatalf("临时发言改变了负责人 %+v %v", got, err)
	}
}

func TestSubareaDirectoryAuthority(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "李", domain.Permanent)
	setChatDefault(t, f, owner.ID, "default")
	in := domain.SubareaInput{TaskInput: domain.TaskInput{Title: "整理订单", WorkspaceWrite: true}}
	if _, err := f.s.CreateSubarea(f.ctx, f.scope, in, key("reject")); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("创建子区不能自行授权写目录 %v", err)
	}
	in.WorkspaceWrite = false
	task, err := f.s.CreateSubarea(f.ctx, f.scope, in, key("create"))
	if err != nil || task.AssigneeMemberID != owner.ID {
		t.Fatalf("缺少默认负责人 %+v %v", task, err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 {
		t.Fatalf("拒绝写入后留下了任务 %+v %v", tasks, err)
	}
	msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: "补充约束：不要读取工作区。"}, key("restrict"), fixtureRouteSpec{})
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		limit, err := r.WorkInputDirectoryLimit(f.scope, msg.Message.ID)
		if err != nil || limit != domain.WorkNoDirectory {
			t.Fatalf("子区补充遗漏目录限制 %q %v", limit, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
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
