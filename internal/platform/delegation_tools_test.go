package platform_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func delegationBody(t *testing.T, input any) string {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func holdDelegationDispatch(t *testing.T, f collaborationFixture) taskRun {
	t.Helper()
	f.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{f.coordinator.ID}, Content: "请说明今天的安排"}, key("hold other execution slot"))
	busy := f.next(t)
	if busy.identity.MemberID != f.coordinator.ID || busy.identity.TaskID != "" {
		t.Fatalf("expected the coordinator's discussion to occupy the other execution slot: %+v", busy.identity)
	}
	return busy
}

func setDelegateTools(t *testing.T, f collaborationFixture, mutation string, tools ...domain.ToolName) {
	t.Helper()
	member := f.child.MemberInput
	member.Tools = tools
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, member, key(mutation)); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationRejectsRemovedInputs(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	busy := holdDelegationDispatch(t, f)
	defer close(busy.release)
	path := f.path() + "/delegations"
	for _, field := range []string{"directory_read", "directory_write"} {
		args := map[string]any{"question": "核对样本", "delegate_member_id": f.child.ID, field: map[string]string{"grant_id": "g", "path": "."}}
		response[any](t, f.request(http.MethodPost, path, delegationBody(t, args), field, ""), http.StatusBadRequest)
		args["idempotency_key"], args["task_id"] = field, f.task.ID
		rpc := response[libraryRPCResult](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", delegationBody(t, args)), http.StatusOK)
		if rpc.Error.Code != -32602 {
			t.Fatalf("委派仍接受参数 %s", field)
		}
	}
	invalid := map[string]any{"question": "核对样本", "delegate_member_id": f.child.ID, "artifacts": []any{}}
	response[any](t, f.request(http.MethodPost, path, delegationBody(t, invalid), "pinned", ""), http.StatusBadRequest)
	response[any](t, f.request(http.MethodPost, f.path()+"/handbacks", `{"report":"结果","artifacts":[]}`, "return-pinned", ""), http.StatusBadRequest)
	invalid["idempotency_key"], invalid["task_id"] = "old-delegation", f.task.ID
	for name, args := range map[string]any{
		"delegate_work": invalid,
		"handback_work": map[string]any{"idempotency_key": "old-report", "task_id": f.task.ID, "report": "结果", "artifacts": []any{}},
	} {
		rpc := response[libraryRPCResult](t, f.tool(owner, domain.MemberMCPPath, name, delegationBody(t, args)), http.StatusOK)
		if rpc.Error.Code != -32602 {
			t.Fatalf("%s 未拒绝旧参数", name)
		}
	}
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request(http.MethodGet, path, "", "", ""), http.StatusOK)
	if len(delegations.Items) != 0 {
		t.Fatal("被拒的委派占用名额")
	}
	history, err := f.s.History(f.ctx, owner.identity.Scope, domain.HistoryQuery{Text: "核对样本"})
	if err != nil || len(history.Items) != 0 {
		t.Fatalf("拒绝的委派留下了消息 %v", err)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(100, domain.Wakeup{})
		if slices.ContainsFunc(queue, func(w domain.Wakeup) bool { return w.TaskID == f.task.ID && w.MemberID == f.child.ID }) {
			t.Fatal("拒绝的委派唤醒了成员")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDelegationRevalidatesHandbackToolBeforeLaunch(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	busy := holdDelegationDispatch(t, f)
	in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "请核对样本"}
	created := response[domain.WorkDelegation](t, f.request(http.MethodPost, f.path()+"/delegations", delegationBody(t, in), "queued-delegation", ""), http.StatusCreated)
	var wakeID domain.ID
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queue, err := r.WakeupQueue(100, domain.Wakeup{})
		for _, wake := range queue {
			if wake.DeliveryID == created.DeliveryID {
				wakeID = wake.ID
				break
			}
		}
		return err
	}); err != nil || wakeID == "" {
		t.Fatalf("queued delegation wakeup = %q, error = %v", wakeID, err)
	}
	setDelegateTools(t, f, "take away handback while queued", domain.ToolListMembers)
	close(busy.release)
	var wake domain.Wakeup
	waitFor(t, func() bool {
		if err := f.db.View(f.ctx, func(r domain.Reader) (err error) { wake, err = r.Wakeup(wakeID); return err }); err != nil {
			t.Fatal(err)
		}
		return wake.State != domain.WakeupPending
	})
	if wake.State != domain.WakeupSuppressed {
		t.Errorf("delegation wakeup after revoking handback permission = %s, want suppressed", wake.State)
	}
	runs, err := f.s.AgentRuns(f.ctx, owner.identity.Scope, f.child.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("stale delegation produced %d execution rounds: %v", len(runs.Items), err)
	}
}

func TestDelegationCanReportWithoutReadingOthersFiles(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	content := "未公开的样本"
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "私人样本.txt", strings.NewReader(content), "owner sample")
	if err != nil {
		t.Fatal(err)
	}
	setDelegateTools(t, f, "allow-read-and-handback", domain.ToolReadAttachment, domain.ToolHandbackWork, domain.ToolListWorkspaceDirectory, domain.ToolWriteWorkspaceFile)
	in := domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核查样本"}
	body := delegationBody(t, domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "delegate"}, TaskID: f.task.ID, DelegationInput: in})
	created := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work", body))
	child := f.next(t)
	defer close(child.release)
	if strings.Contains(child.request.Prompt, string(file.ID)) || strings.Contains(child.request.Prompt, content) {
		t.Fatal("受托者收到未投递的附件")
	}
	rpc := response[libraryRPCResult](t, f.tool(child, domain.MemberMCPPath, "read_attachment",
		delegationBody(t, domain.ToolReadAttachmentInput{AttachmentID: file.ID})), http.StatusOK)
	if p := libraryToolPayload[domain.Problem](t, rpc, true); p.Code != domain.Forbidden {
		t.Fatal("受托者能读取未投递的附件")
	}
	if child.identity.AttemptID != "" {
		t.Fatal("受托者占用了负责人执行记录")
	}
	for _, call := range []domain.MemberCall{
		{Name: domain.ToolListWorkspaceDirectory, Input: domain.ToolListWorkspaceDirectoryInput{ReadGrantID: created.ID, Path: "."}},
		{Name: domain.ToolWriteWorkspaceFile, Input: domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write"}, WriteGrantID: created.ID, Path: "sample.txt", Content: content}},
	} {
		call.PayloadSHA256 = key(string(call.Name)).PayloadSHA256
		if _, err := f.s.CallMemberTool(f.ctx, child.identity, call); !errors.Is(err, domain.Forbidden) {
			t.Fatalf("受托者调用 %s 未被拒绝 %v", call.Name, err)
		}
	}
	setDelegateTools(t, f, "only-handback", domain.ToolHandbackWork)
	report := domain.ToolHandbackInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "report"}, TaskID: f.task.ID, DelegationID: created.ID,
		HandbackInput: domain.HandbackInput{Report: "已完成样本核对"}}
	got := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", delegationBody(t, report)))
	if got.DelegationID != created.ID || got.MemberID != f.child.ID || got.AuthorTurnID != child.identity.TurnID || got.Report != report.Report {
		t.Fatalf("报告与来源不匹配 %+v", got)
	}
}
