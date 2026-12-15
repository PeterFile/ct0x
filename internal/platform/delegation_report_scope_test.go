package platform_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDelegatedReportsStayWithinTask(t *testing.T) {
	f := collaborationSetup(t, false)
	channel := channelAPI(f.scope)
	request := func(method, path, mutation string, input any) *httptest.ResponseRecorder {
		return libraryRequest(t, f.server, method, path, mutation, "", input)
	}
	release := func(run taskRun) func() {
		stop := sync.OnceFunc(func() { close(run.release) })
		t.Cleanup(stop)
		return stop
	}
	delegate := func(task domain.Task, owner taskRun) (taskRun, domain.ID) {
		t.Helper()
		if owner.identity.TaskID != task.ID || owner.identity.MemberID != f.owner.ID {
			t.Fatalf("expected the owner's execution for task %s, got task %s and member %s", task.ID, owner.identity.TaskID, owner.identity.MemberID)
		}
		in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "请整理本任务的样本"}
		path := channel + "/tasks/" + string(task.ID) + "/delegations"
		created := libraryResponse[domain.WorkDelegation](t, request(http.MethodPost, path, "delegate-"+string(task.ID), in), http.StatusCreated)
		run := f.next(t)
		if created.TaskID != task.ID || run.identity.TaskID != task.ID || run.identity.MemberID != f.child.ID || run.identity.Scope != owner.identity.Scope {
			t.Fatalf("expected a delegated execution for task %s and member %s, got task %s and member %s", task.ID, f.child.ID, run.identity.TaskID, run.identity.MemberID)
		}
		return run, created.ID
	}
	handback := func(run taskRun, task, delegation domain.ID, text string) (domain.WorkReport, error) {
		t.Helper()
		return policyMCP[domain.WorkReport](t, f.server, run.request.MCPToken, domain.ToolHandbackWork,
			domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report-" + string(delegation)}, TaskID: task,
				DelegationID: delegation, HandbackInput: domain.HandbackInput{Report: text}})
	}
	owner := f.next(t)
	stopOwner := release(owner)
	firstDelegate, firstID := delegate(f.task, owner)
	stopFirst := release(firstDelegate)
	const body = "第一批样本已核对"
	first, err := handback(firstDelegate, f.task.ID, firstID, body)
	if err != nil || first.ID == "" || first.TaskID != f.task.ID || first.DelegationID != firstID ||
		first.MemberID != f.child.ID || first.AuthorTurnID != firstDelegate.identity.TurnID || first.Report != body {
		t.Fatalf("首份报告正文或来源错误 %v", err)
	}
	retry, err := handback(firstDelegate, f.task.ID, firstID, body)
	if err != nil || retry.ID != first.ID {
		t.Fatalf("重放原报告失败 %v", err)
	}
	if _, err := handback(firstDelegate, f.task.ID, firstID, "改写第一份报告"); !errors.Is(err, domain.Conflict) {
		t.Fatalf("同键异文未被拒绝 %v", err)
	}
	stopFirst()
	stopOwner()
	f.waitForSettled(t, firstDelegate.identity.TurnID)
	f.waitForSettled(t, owner.identity.TurnID)

	otherTask := libraryResponse[domain.Task](t, request(http.MethodPost, channel+"/tasks", "second-task", domain.TaskInput{
		Title: "核查另一批样本", Requirement: "有一条可复核证据", AssigneeMemberID: f.owner.ID,
	}), http.StatusCreated)
	if otherTask.ID == f.task.ID || otherTask.ChannelID != f.task.ChannelID {
		t.Fatalf("expected a different task in the same channel, got task %s in channel %s", otherTask.ID, otherTask.ChannelID)
	}
	libraryResponse[domain.MessageResult](t, request(http.MethodPost, channel+"/messages", "second-discussion", domain.MessageInput{
		RecipientMemberIDs: []domain.ID{f.owner.ID}, Content: "讨论第二项草稿，先提请授权",
	}), http.StatusCreated)
	discussion := f.next(t)
	if discussion.identity.TaskID == f.task.ID {
		release(discussion)()
		f.waitForSettled(t, discussion.identity.TurnID)
		discussion = f.next(t)
	}
	stopDiscussion := release(discussion)
	if discussion.identity.TaskID != "" || discussion.identity.MemberID != f.owner.ID {
		t.Fatalf("expected the owner's channel discussion, got %+v", discussion.identity)
	}
	decision, err := policyMCP[domain.Decision](t, f.server, discussion.request.MCPToken, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "ask-second-authorization"}, TaskID: otherTask.ID, Question: "授权核查另一批样本",
	})
	if err != nil || decision.Kind != domain.AuthorizationDecision || decision.TaskID != otherTask.ID {
		t.Fatalf("expected authorization for the second task: %+v, %v", decision, err)
	}
	approve := 0
	libraryResponse[domain.Decision](t, request(http.MethodPost, "/api/v1/me/decisions/"+string(decision.ID)+"/answer", "authorize-second-task",
		domain.AnswerInput{Version: decision.Version, OptionIndex: &approve}), http.StatusOK)
	stopDiscussion()
	otherOwner := f.next(t)
	release(otherOwner)
	otherDelegate, secondID := delegate(otherTask, otherOwner)
	release(otherDelegate)

	if _, err := handback(otherDelegate, f.task.ID, firstID, body); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("另一任务重放首份报告未被拒绝 %v", err)
	}
	if _, err := handback(otherDelegate, otherTask.ID, firstID, "跨任务交回"); !errors.Is(err, domain.Forbidden) {
		t.Fatalf("另一任务引用原委派未被拒绝 %v", err)
	}
	second, err := handback(otherDelegate, otherTask.ID, secondID, "第二批样本已核对")
	if err != nil || second.ID == "" || second.ID == first.ID || second.TaskID != otherTask.ID || second.DelegationID != secondID ||
		second.AuthorTurnID != otherDelegate.identity.TurnID || second.MemberID != f.child.ID {
		t.Fatalf("第二份报告未独立保存 %v", err)
	}
	for _, item := range []struct {
		report domain.WorkReport
		other  domain.ID
	}{{first, otherTask.ID}, {second, f.task.ID}} {
		reportsPath := channel + "/tasks/" + string(item.report.TaskID) + "/reports"
		page := libraryResponse[domain.Page[domain.WorkReport]](t, request(http.MethodGet, reportsPath, "", nil), http.StatusOK)
		if len(page.Items) != 1 || page.Items[0].ID != item.report.ID || page.NextCursor != "" {
			t.Fatal("报告重复或串入其他任务")
		}
		saved := libraryResponse[domain.WorkReport](t, request(http.MethodGet, reportsPath+"/"+string(item.report.ID), "", nil), http.StatusOK)
		if saved.Report != item.report.Report || saved.AuthorTurnID != item.report.AuthorTurnID || saved.NoticeMessageID != item.report.NoticeMessageID {
			t.Fatal("报告正文、来源或通知发生变化")
		}
		libraryResponse[any](t, request(http.MethodGet, channel+"/tasks/"+string(item.other)+"/reports/"+string(item.report.ID), "", nil), http.StatusNotFound)
	}
}
