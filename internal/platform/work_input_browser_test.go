package platform_test

import (
	"database/sql"
	"os"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestWorkInputBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_WORK_INPUT_E2E") != "1" {
		t.Skip("设置 AW_RUN_WORK_INPUT_E2E=1 运行工作输入检查")
	}
	f := newFixture(t)
	worker := f.member(t, "负责人", domain.Permanent)
	request := f.routedMessage(t, domain.MessageInput{Content: "请完成结果计算"}, key("start work input"),
		fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: "求出结果", SpeakerNames: []string{worker.Name}})
	scope := request.Message.Scope
	task := approveFixtureTask(t, f, request, "authorize work input")
	before, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || before.Assignment == nil || before.Mandate == nil {
		t.Fatalf("初始分派 %+v %v", before, err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_WORK_INPUT_EVIDENCE"), "work-input")
	after, err := f.s.Task(f.ctx, scope, task.ID)
	if err != nil || after.Revision != before.Revision+1 || after.Assignment == nil || after.Mandate == nil ||
		after.Assignment.ID == before.Assignment.ID || after.Mandate.ID == before.Mandate.ID ||
		after.Assignment.MemberID != worker.ID || len(after.Impacts) != 1 {
		t.Fatalf("更新分派 %+v %v", after, err)
	}
	inputs, err := f.s.WorkInputs(f.ctx, scope, task.ID, domain.PageQuery{Limit: 20})
	if err != nil || len(inputs.Items) != 2 {
		t.Fatalf("工作输入 %+v %v", inputs, err)
	}
	db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	impact := after.Impacts[0]
	for _, input := range inputs.Items {
		if input.Scope != scope || input.TaskID != task.ID || input.WorkerMemberID != worker.ID || input.Status != "pending" {
			t.Fatalf("工作输入范围 %+v", input)
		}
		if input.ID == impact.InputID {
			if input.Content != "请核对合计" || input.Constraint != "保留两位小数" || input.TaskRevision != after.Revision ||
				input.AssignmentID != after.Assignment.ID || input.MandateID != after.Mandate.ID || impact.TaskID != task.ID ||
				impact.TaskRevision != after.Revision || input.AfterRevision != input.BeforeRevision+1 {
				t.Fatalf("约束变更 %+v %+v", input, impact)
			}
		} else if input.Content != "请补充计算依据" || input.Constraint != "" || input.TaskRevision != before.Revision ||
			input.AssignmentID != before.Assignment.ID || input.MandateID != before.Mandate.ID {
			t.Fatalf("普通输入 %+v", input)
		}
		page, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: input.SourceMessageID})
		if err != nil || len(page.Items) != 1 || page.Items[0].SubareaID != task.ID || page.Items[0].Content != input.Content ||
			page.Items[0].SenderID != domain.LocalUser {
			t.Fatalf("子区原话 %+v %v", page, err)
		}
		var queued int
		err = db.QueryRow("SELECT count(*) FROM deliveries WHERE message_id=? AND recipient_member_id=? AND task_input=1 AND state='queued'",
			input.SourceMessageID, worker.ID).Scan(&queued)
		if err != nil || queued != 1 {
			t.Fatalf("工作输入排队 %d %v", queued, err)
		}
	}
	notices, err := f.s.History(f.ctx, scope, domain.HistoryQuery{MessageID: impact.NoticeMessageID})
	if err != nil || len(notices.Items) != 1 || notices.Items[0].SubareaID != task.ID || notices.Items[0].SenderID != domain.Platform {
		t.Fatalf("变更通知 %+v %v", notices, err)
	}
}
