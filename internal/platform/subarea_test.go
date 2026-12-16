package platform_test

import (
	"errors"
	"fmt"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSubareaReadAndQuote(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	opening := f.message(t, domain.MessageInput{Content: "说说近况", RecipientMemberIDs: []domain.ID{f.child.ID}}, key("chat")).Message
	chat := f.next(t)
	defer close(chat.release)
	send := func(run taskRun, i int64) domain.Message {
		t.Helper()
		text := fmt.Sprintf("第%d条消息", i)
		result, err := f.s.CallMemberTool(f.ctx, run.identity, domain.MemberCall{Name: domain.ToolSendMessage, PayloadSHA256: key(text).PayloadSHA256, Input: domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: text}, Content: text}})
		if err != nil {
			t.Fatal(err)
		}
		message := result.(domain.MessageResult).Message
		if message.Sequence != i {
			t.Fatalf("sequence %d, want %d", message.Sequence, i)
		}
		return message
	}
	var start domain.Page[domain.Message]
	consoleREST(t, f.fixture, channelAPI(f.scope)+"/messages", &start)
	entries := 0
	for _, m := range start.Items {
		if m.SubareaEntry && m.TaskID == f.task.ID && m.SubareaID == "" {
			entries++
		}
	}
	if entries != 1 {
		t.Fatalf("主频道显示 %d 个子区入口", entries)
	}
	prior, err := f.s.Inbox(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, channel := range prior {
		if _, err := f.s.MarkInboxRead(f.ctx, domain.InboxReadInput{Channels: []domain.InboxBoundary{channel.InboxBoundary}}, key("initial"+string(channel.ThroughMessageID))); err != nil {
			t.Fatal(err)
		}
	}
	for i := opening.Sequence + 1; i <= 100; i++ {
		send(chat, i)
	}
	events := consoleEvents(t, f.fixture, f.scope)
	area := send(owner, 101)
	main := send(chat, 102)
	if _, err := f.s.MarkInboxRead(f.ctx, domain.InboxReadInput{Channels: []domain.InboxBoundary{{Scope: f.scope, ThroughMessageID: main.ID}}}, key("main read")); err != nil {
		t.Fatal(err)
	}
	quote := f.message(t, domain.MessageInput{Content: "只引用背景，不用开工", ReplyToMessageID: area.ID}, key("quote")).Message
	list, err := f.s.Inbox(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("消息 %d 关联任务=%t，主频道读至 %d，剩余未读分组=%d，引用 %d 继承任务=%t", area.Sequence, area.TaskID == f.task.ID, main.Sequence, len(list), quote.Sequence, quote.TaskID == f.task.ID)
	if len(list) != 1 || list[0].ThroughMessageID != area.ID || list[0].Unread != 1 {
		t.Error("第 101 条仍应未读")
	}
	if quote.Sequence != 103 || quote.TaskID != "" {
		t.Error("第 103 条不能自动关联执行目标")
	}
	if quote.SubareaID != "" || area.SubareaID != f.task.ID || main.SubareaID != "" {
		t.Fatal("引用改变了消息位置")
	}
	if len(list) != 1 || list[0].SubareaID != f.task.ID || list[0].SubareaName != f.task.Title {
		t.Fatal("未读没有标识子区")
	}
	if _, err := f.s.MarkInboxRead(f.ctx, domain.InboxReadInput{Channels: []domain.InboxBoundary{{Scope: f.scope, ThroughMessageID: area.ID}}}, key("wrong stream")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("跨区标记应失败 %v", err)
	}
	checkPage := func(path string, ids ...domain.ID) {
		t.Helper()
		var page domain.Page[domain.Message]
		consoleREST(t, f.fixture, channelAPI(f.scope)+path, &page)
		if len(page.Items) != len(ids) {
			t.Fatalf("请求 %s 返回 %d 条消息，应为 %d 条", path, len(page.Items), len(ids))
		}
		for i, id := range ids {
			if page.Items[i].ID != id {
				t.Fatalf("请求 %s 第 %d 条位置错误", path, i)
			}
		}
	}
	subarea := "subarea_id=" + string(f.task.ID)
	checkPage("/messages?after_sequence=100", main.ID, quote.ID)
	checkPage("/messages?after_sequence=100&subarea_id=", main.ID, quote.ID)
	checkPage("/messages?before=103&limit=1", main.ID)
	checkPage("/history?after_sequence=100&"+subarea, area.ID)
	checkPage("/messages?q=101&subarea_id=")
	checkPage("/messages?q=101", area.ID)
	checkPage("/messages?message_id="+string(area.ID), area.ID)
	checkPage("/messages?message_id=" + string(quote.ID) + "&" + subarea)
	var tasks domain.Page[domain.Task]
	consoleREST(t, f.fixture, channelAPI(f.scope)+"/tasks", &tasks)
	if len(tasks.Items) != 1 || tasks.Items[0].Preview == nil {
		t.Fatal("没有返回子区摘要")
	}
	latest := tasks.Items[0].Preview
	if latest.Excerpt != area.Content || latest.SenderID != area.SenderID || !latest.CreatedAt.Equal(area.CreatedAt) {
		t.Fatal("子区摘要未取本区最后一条发言")
	}
	var preview domain.Page[domain.InboxMessage]
	consoleREST(t, f.fixture, channelAPI(f.scope)+"/inbox?"+subarea, &preview)
	if len(preview.Items) != 1 || preview.Items[0].ID != area.ID {
		t.Fatal("未读预览所处子区错误")
	}
	var seen bool
	for _, ev := range drainConsoleEvents(events) {
		if ev.Type == domain.EventMessage && ev.EntityID == area.ID {
			seen = true
			if ev.SubareaID != f.task.ID {
				t.Fatal("实时消息缺少子区位置")
			}
		}
	}
	if !seen {
		t.Fatal("没有收到子区新消息")
	}
	waitFor(t, func() bool {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: quote.ID})
		return err == nil && len(page.Items) == 1 && page.Items[0].Route != nil && page.Items[0].Route.Status != domain.MessageRoutePending
	})
	inputs, err := f.s.WorkInputs(f.ctx, f.scope, f.task.ID, domain.PageQuery{})
	if err != nil || len(inputs.Items) != 0 {
		t.Fatalf("主频道引用产生了执行输入 %v", err)
	}
}

func TestSubareaGuestAndOwnerQuestion(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	main := f.message(t, domain.MessageInput{Content: "先讨论", RecipientMemberIDs: []domain.ID{f.coordinator.ID}}, key("launch main"))
	channelRun := f.next(t)
	question := consoleQuestion(t, f.fixture, channelRun.identity, "", "相同问题", "main question")
	close(channelRun.release)
	f.waitForSettled(t, channelRun.identity.TurnID)
	guest := f.message(t, domain.MessageInput{SubareaID: f.task.ID, Content: "请帮我 Review 一下", RecipientMemberIDs: []domain.ID{f.child.ID}, ReplyToMessageID: main.Message.ID}, key("invite"))
	if guest.Message.SubareaID != f.task.ID || guest.Message.TaskID != "" {
		t.Fatal("跨区引用改变了位置或执行目标")
	}
	guestRun := f.next(t)
	defer close(guestRun.release)
	if guestRun.identity.MemberID != f.child.ID || guestRun.identity.TaskID != "" {
		t.Fatal("临时发言变更了负责人")
	}
	_, err := f.s.CallMemberTool(f.ctx, guestRun.identity, domain.MemberCall{Name: domain.ToolProposeTaskDecision, Input: domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "guest-question"}, Question: "相同问题"}, PayloadSHA256: key("guest-question").PayloadSHA256})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatal("临时发言者不能代负责人提问", err)
	}
	areaQuestion := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "相同问题", "owner question")
	if areaQuestion.ID == question.ID || areaQuestion.SubareaID != f.task.ID || areaQuestion.TaskID != f.task.ID {
		t.Fatal("跨区问题被合并或提问改变了任务关联")
	}
	input := domain.AnswerInput{Version: areaQuestion.Version, Text: "只看工作日", ChatSource: &domain.ChatAnswerSource{Scope: f.scope, MessageID: areaQuestion.SourceMessageID, SubareaID: "other"}}
	if _, err := f.s.AnswerDecision(f.ctx, areaQuestion.ID, input, key("wrong answer")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("跨区来源未被拒绝 %v", err)
	}
	input.ChatSource.SubareaID = f.task.ID
	answer, err := f.s.AnswerDecision(f.ctx, areaQuestion.ID, input, key("guest answer"))
	if err != nil {
		t.Fatal(err)
	}
	var page domain.Page[domain.Message]
	consoleREST(t, f.fixture, channelAPI(f.scope)+"/messages?subarea_id="+string(f.task.ID), &page)
	if len(page.Items) < 3 || page.Items[0].ID != answer.AnswerMessageID || page.Items[0].ReplyToMessageID != areaQuestion.SourceMessageID || page.Items[1].ID != areaQuestion.SourceMessageID || page.Items[2].ID != guest.Message.ID {
		t.Fatalf("临时发言及答复不在原处，共 %d 条", len(page.Items))
	}
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil || task.AssigneeMemberID != f.owner.ID {
		t.Fatal("临时发言后负责人改变")
	}
}

func TestSubareaBackgroundDelegation(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	input := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核查这份抽样结果"}
	body := delegationBody(t, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "background"}, TaskID: f.task.ID, DelegationInput: input})
	delegated := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", body))
	child := f.next(t)
	defer close(child.release)
	args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"样本无缺失"}`, f.task.ID, delegated.ID)
	report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
	recorded, err := f.s.WorkReport(f.ctx, f.scope, f.task.ID, report.ID)
	if err != nil || recorded.Report != "样本无缺失" {
		t.Fatalf("未保留委派报告 %v", err)
	}
	tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(tasks.Items) != 1 || tasks.Items[0].Preview != nil {
		t.Fatalf("后台消息不能作为子区摘要 %v", err)
	}
	for _, id := range []domain.ID{delegated.NoticeMessageID, report.NoticeMessageID} {
		page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: id})
		if err != nil || len(page.Items) != 0 {
			t.Fatalf("委派投递出现在消息流 %v", err)
		}
		input := domain.MessageInput{SubareaID: f.task.ID, Content: "继续修改样本", ReplyToMessageID: id}
		if _, err := f.s.SendMessage(f.ctx, f.scope, input, key(string(id))); !errors.Is(err, domain.NotFound) {
			t.Fatalf("后台委派消息不应成为可引用的原话 %v", err)
		}
	}
	list, err := f.s.Inbox(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.SubareaID == f.task.ID {
			t.Fatal("后台委派产生了子区未读")
		}
	}
}
