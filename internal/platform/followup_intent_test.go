package platform_test

import (
	"errors"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestFollowupQuestionsStayInChat(t *testing.T) {
	for _, location := range []string{"subarea", "main"} {
		t.Run(location, func(t *testing.T) {
			f, task, owner, admin, reply := closedSubarea(t)
			recipient := owner.ID
			queries := []domain.MessageInput{
				{SubareaID: task.ID, Content: "修改记录发我看看"},
				{SubareaID: task.ID, Content: "改了啥"},
				{SubareaID: task.ID, Content: "改了哪里"},
				{SubareaID: task.ID, Content: "修改结果如何"},
				{SubareaID: task.ID, Content: "修改 Review 按钮如何实现"},
				{SubareaID: task.ID, Content: "修改日期的成本高不高"},
				{SubareaID: task.ID, Content: "继续修改有风险"},
				{SubareaID: task.ID, Content: "请 Review 一下将日期改为 UTC 的影响"},
				{SubareaID: task.ID, Content: "修改 Review 按钮还有必要吗？"},
			}
			if location == "main" {
				recipient = admin.ID
				queries = []domain.MessageInput{
					{ReplyToMessageID: reply, Content: "为什么要继续修改"},
					{ReplyToMessageID: reply, Content: "继续修改还有必要吗？"},
					{References: []domain.MessageReference{{Kind: "task", TaskID: task.ID}}, Content: "当前做到哪一步了？"},
				}
			}
			var sent []domain.Message
			for _, in := range queries {
				msg := f.routedMessage(t, in, key(in.Content), fixtureRouteSpec{})
				if msg.Message.SubareaID != in.SubareaID || len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != recipient || msg.Deliveries[0].TaskInput {
					t.Errorf("%q 未留在原处聊天", in.Content)
				}
				sent = append(sent, msg.Message)
			}
			state, err := f.s.Task(f.ctx, f.scope, task.ID)
			if err != nil || state.Status != domain.TaskCompleted {
				t.Fatalf("追问改变了任务状态 %s %v", state.Status, err)
			}
			run := startOfflineTask(t, f, "")
			api := libraryAPI(t, f)
			for _, msg := range sent {
				if !strings.Contains(run.request.Prompt, string(msg.ID)) {
					t.Fatalf("本轮未收到 %q", msg.Content)
				}
				_, err := policyMCP[domain.Task](t, api, run.request.MCPToken, domain.ToolCoordinateTask, domain.ToolCoordinateTaskInput{
					ToolWrite: domain.ToolWrite{IdempotencyKey: string(msg.ID)}, Action: "append", TaskID: task.ID, SourceMessageID: msg.ID,
				})
				if !errors.Is(err, domain.Forbidden) {
					t.Errorf("追问 %q 被追加为执行输入 %v", msg.Content, err)
				}
			}
			inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
			if err != nil || len(inputs.Items) != 0 {
				t.Fatalf("追问产生了 %d 项执行输入 %v", len(inputs.Items), err)
			}
		})
	}
}

func TestFollowupAmbiguousChange(t *testing.T) {
	f, task, owner, _, _ := closedSubarea(t)
	for _, text := range []string{"修改记录", "改了导出字段"} {
		msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: text}, key(text), fixtureRouteSpec{})
		if len(msg.Deliveries) != 1 || msg.Deliveries[0].RecipientMemberID != owner.ID || msg.Deliveries[0].TaskInput {
			t.Errorf("%q 应由原负责人接话", text)
		}
	}
	state, err := f.s.Task(f.ctx, f.scope, task.ID)
	if err != nil || state.Status != domain.TaskCompleted {
		t.Fatalf("不明确的追加改变了任务状态 %s %v", state.Status, err)
	}
}

func TestFollowupExplicitChangeTargets(t *testing.T) {
	f, task, owner, _, _ := closedSubarea(t)
	for i, text := range []string{
		"请修改 Review 按钮文案", "将评审文字改为评价", "修复帮助页如何提交按钮",
		"请继续修改，保留原来的 Review 按钮", "补充要求：添加评审入口", "继续修改有风险的提示文案",
	} {
		msg := f.routedMessage(t, domain.MessageInput{SubareaID: task.ID, Content: text}, key(text), fixtureRouteSpec{})
		inputs, err := f.s.WorkInputs(f.ctx, f.scope, task.ID, domain.PageQuery{})
		if err != nil || len(inputs.Items) != i+1 || inputs.Items[0].SourceMessageID != msg.Message.ID || inputs.Items[0].Content != text || inputs.Items[0].WorkerMemberID != owner.ID {
			t.Errorf("%q 未按原话追加给原负责人，现有 %d 项输入 %v", text, len(inputs.Items), err)
		}
	}
}
