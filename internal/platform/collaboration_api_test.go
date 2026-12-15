package platform_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/provider"
)

type taskRun struct {
	request  domain.RunRequest
	identity domain.ExecutionIdentity
	release  chan struct{}
	outcome  chan domain.RunState
}

type collaborationFixture struct {
	fixture
	server                    *http.Server
	owner, child, coordinator domain.Member
	task                      domain.Task
	running                   chan taskRun
	wait                      time.Duration
}

func collaborationSetup(t *testing.T, workspaceWrite bool, adapters ...provider.AdapterDescriptor) collaborationFixture {
	t.Helper()
	return collaborationSetupWithDescription(t, workspaceWrite, "", adapters...)
}

func collaborationSetupWithDescription(t *testing.T, workspaceWrite bool, description string, adapters ...provider.AdapterDescriptor) collaborationFixture {
	t.Helper()
	return collaborationSetupWithWait(t, workspaceWrite, description, 0, adapters...)
}

func collaborationSetupWithWait(t *testing.T, workspaceWrite bool, description string, wait time.Duration, adapters ...provider.AdapterDescriptor) collaborationFixture {
	t.Helper()
	f := collaborationFixture{fixture: newFixture(t, adapters...), running: make(chan taskRun, 8), wait: wait}
	f.owner = f.member(t, "任务负责人", domain.Permanent)
	f.child = f.member(t, "协作成员", domain.Permanent)
	f.coordinator = f.member(t, "协调员", domain.Permanent)
	var err error
	f.server, err = httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress, UserVersion: 100}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true,
		CoordinatorMemberID: f.coordinator.ID, DiscussionBudget: 4}, key("collaboration policy"))
	if err != nil {
		t.Fatal(err)
	}
	if workspaceWrite {
		_, err = f.s.SaveGrant(f.ctx, f.scope, "", domain.GrantInput{MemberID: f.owner.ID, Root: t.TempDir(), Scope: domain.ReadWrite}, key("owner write grant"))
		if err != nil {
			t.Fatal(err)
		}
	}
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查固定版本", Description: description, Requirement: "有一条可复核证据",
		AssigneeMemberID: f.owner.ID, WorkspaceWrite: workspaceWrite}, key("collaboration draft"))
	if err != nil {
		t.Fatal(err)
	}
	f.startCollaborationRuns(t)
	f.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{f.owner.ID},
		Content: "讨论此草稿，先提请授权"}, key("discuss collaboration draft"))
	discussion := f.next(t)
	defer close(discussion.release)
	if discussion.identity.MemberID != f.owner.ID || discussion.identity.TaskID != "" {
		t.Fatalf("expected the owner's discussion run, got member %q task %q", discussion.identity.MemberID, discussion.identity.TaskID)
	}
	ask := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, TaskID: f.task.ID, Question: "授权这项工作"}
	result, err := f.s.CallMemberTool(f.ctx, discussion.identity, domain.MemberCall{Name: domain.ToolProposeTaskDecision, Input: ask, PayloadSHA256: key("ask").PayloadSHA256})
	if err != nil {
		t.Fatalf("propose task authorization: %v", err)
	}
	decision, ok := result.(domain.Decision)
	if !ok || decision.Kind != domain.AuthorizationDecision || decision.TaskID != f.task.ID || decision.Status != domain.DecisionOpen {
		t.Fatalf("expected a pending authorization for task %q, got %+v", f.task.ID, result)
	}
	approve := 0
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &approve}, key("authorize collaboration task")); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f collaborationFixture) startCollaborationRuns(t *testing.T) {
	t.Helper()
	var runCount atomic.Int64
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := req.NativeSessionID
		if native == "" {
			native = fmt.Sprintf("stub-%d", runCount.Add(1))
		}
		var worker *domain.NativeWorkerReceipt
		event := domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: native}
		if req.NativeScope != nil {
			if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(), Worker: domain.NativeWorkerIdentity{
				PID: process.PID + 1, BootID: process.BootID, StartedAt: "native", PIDNamespace: "123", NetworkNamespace: "456", LandlockABI: 8}}
			if err := emit(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			event.Process = nil
			worker = &domain.NativeWorkerReceipt{Lease: lease, Drained: true}
		}
		if err := emit(event); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeWorker: worker, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &at}
		run := taskRun{request: req, release: make(chan struct{}), outcome: make(chan domain.RunState, 1)}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		run.identity = id
		f.running <- run
		select {
		case receipt.State = <-run.outcome:
		case <-run.release:
		case <-ctx.Done():
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f collaborationFixture) next(t *testing.T) taskRun {
	t.Helper()
	select {
	case run := <-f.running:
		return run
	case <-time.After(max(4*time.Second, f.wait)):
		t.Fatal("未启动预期的执行轮次")
		return taskRun{}
	}
}

func (f collaborationFixture) path() string {
	return fmt.Sprintf("/api/v1/projects/%s/channels/%s/tasks/%s", f.scope.ProjectID, f.scope.ChannelID, f.task.ID)
}

func (f collaborationFixture) request(method, path, body, key, bearer string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+f.server.Addr+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
		r.Header.Set("Accept", "application/json, text/event-stream")
	}
	w := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(w, r)
	return w
}

func (f collaborationFixture) tool(run taskRun, endpoint, name, args string) *httptest.ResponseRecorder {
	return f.request("POST", endpoint, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args), "", run.request.MCPToken)
}

func response[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var result T
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("response = %d %s, want %d", w.Code, w.Body.String(), status)
	}
	return result
}

func toolResponse[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	envelope := response[struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}](t, w, 200)
	var out T
	if envelope.Result.IsError || len(envelope.Result.Content) != 1 || json.Unmarshal([]byte(envelope.Result.Content[0].Text), &out) != nil {
		t.Fatalf("tool call failed: %s", w.Body.String())
	}
	return out
}

func TestTaskCollaborationRESTAndChildMCP(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	if owner.identity.MemberID != f.owner.ID || owner.identity.TaskID != f.task.ID {
		t.Fatalf("owner run = %+v", owner.identity)
	}
	path := f.path()
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请核查小样本"}`, f.child.ID)
	created := response[domain.WorkDelegation](t, f.request("POST", path+"/delegations", body, "delegate", ""), 201)
	if created.ID == "" || created.TaskID != f.task.ID || created.AuthorTurnID != owner.identity.TurnID ||
		created.AuthorAttemptID != owner.identity.AttemptID || created.OwnerMemberID != f.owner.ID || created.DelegateMemberID != f.child.ID {
		t.Fatalf("delegation provenance = %+v", created)
	}
	replayed := response[domain.WorkDelegation](t, f.request("POST", path+"/delegations", body, "delegate", ""), 201)
	if replayed.ID != created.ID {
		t.Fatalf("retry = %+v, want %s", replayed, created.ID)
	}
	response[any](t, f.request("POST", path+"/delegations", strings.Replace(body, "核查", "复核", 1), "delegate", ""), 409)
	response[any](t, f.request("POST", path+"/delegations", strings.TrimSuffix(body, "}")+`,"owner_member_id":"forged"}`, "forge", ""), 400)

	child := f.next(t)
	if child.request.NetworkMode != domain.NetworkOffline {
		t.Fatalf("delegation network mode = %q", child.request.NetworkMode)
	}
	if child.identity.MemberID != f.child.ID || child.identity.TaskID != f.task.ID || child.identity.AttemptID != "" {
		t.Fatalf("child run = %+v", child.identity)
	}
	if !child.request.SingleUse || child.request.SessionID != child.identity.TurnID {
		t.Errorf("delegation provider session = %q, single-use = %t, want single-use session %q", child.request.SessionID, child.request.SingleUse, child.identity.TurnID)
	}
	args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"样本无缺失"}`, f.task.ID, created.ID)
	toolError := response[libraryRPCResult](t, f.tool(child, domain.MemberMCPPath, "confirm_work_input",
		`{"idempotency_key":"confirm","work_input_id":"other"}`), http.StatusOK)
	if problem := libraryToolPayload[domain.Problem](t, toolError, true); problem.Code != domain.Forbidden {
		t.Fatalf("受托成员代替负责人确认补充要求，期望拒绝，实际 %s", problem.Code)
	}
	report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
	if report.ID == "" || report.DelegationID != created.ID || report.MemberID != f.child.ID || report.AuthorTurnID != child.identity.TurnID {
		t.Fatalf("child report = %+v", report)
	}
	if retry := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args)); retry.ID != report.ID {
		t.Fatalf("child retry = %+v", retry)
	}
	duplicate := f.tool(child, domain.MemberMCPPath, "handback_work", strings.Replace(args, `"report","task_id"`, `"another","task_id"`, 1))
	if !strings.Contains(duplicate.Body.String(), `"isError":true`) {
		t.Fatalf("second final report = %d %s", duplicate.Code, duplicate.Body.String())
	}
	close(child.release)

	handback := response[domain.WorkReport](t, f.request("POST", path+"/handbacks", `{"report":"请协调员重新确认后续范围"}`, "handback", ""), 201)
	if handback.ID == "" || handback.DelegationID != "" || handback.AuthorTurnID != owner.identity.TurnID ||
		handback.AuthorAttemptID != owner.identity.AttemptID || handback.TaskRevision != created.TaskRevision {
		t.Fatalf("handback = %+v", handback)
	}
	coordinator := f.next(t)
	if coordinator.identity.MemberID != f.coordinator.ID || coordinator.identity.TaskID != "" {
		t.Fatalf("coordinator handback = %+v", coordinator.identity)
	}
	close(coordinator.release)
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request("GET", path+"/delegations", "", "", ""), 200)
	if len(delegations.Items) != 1 || delegations.Items[0].ID != created.ID || delegations.Items[0].Status != "reported" {
		t.Fatalf("delegations = %+v", delegations)
	}
	workPath := channelAPI(f.scope) + "/members/" + string(f.child.ID) + "/work"
	work := response[domain.Page[domain.MemberWorkItem]](t, f.request("GET", workPath, "", "", ""), http.StatusOK)
	matched := 0
	for _, item := range work.Items {
		if item.Kind != "delegation" || item.ID != created.ID {
			continue
		}
		matched++
		if item.TaskID != f.task.ID || item.State != delegations.Items[0].Status || item.Section != "history" {
			t.Fatalf("工作面板与已交回的委派状态不一致 %+v", item)
		}
	}
	if matched != 1 {
		t.Fatalf("重复交回后，成员工作历史应只保留一条对应委派，实际有 %d 条", matched)
	}
	provenance := response[domain.Page[struct {
		AuthorID domain.ID `json:"author_id"`
	}]](t, f.request("GET", path+"/delegations", "", "", ""), 200)
	if provenance.Items[0].AuthorID != domain.LocalUser {
		t.Fatalf("local author = %+v", provenance.Items)
	}
	reports := response[domain.Page[domain.WorkReport]](t, f.request("GET", path+"/reports?limit=1", "", "", ""), 200)
	if len(reports.Items) != 1 || reports.Items[0].ID != handback.ID || reports.NextCursor == "" {
		t.Fatalf("reports first page = %+v", reports)
	}
	older := response[domain.Page[domain.WorkReport]](t, f.request("GET", path+"/reports?limit=1&before="+reports.NextCursor, "", "", ""), 200)
	if len(older.Items) != 1 || older.Items[0].ID != report.ID || older.Items[0].NoticeMessageID != report.NoticeMessageID ||
		older.Items[0].MandateID != report.MandateID {
		t.Fatalf("reports next page = %+v", older)
	}
	for _, item := range []domain.WorkReport{handback, report} {
		saved := response[domain.WorkReport](t, f.request("GET", path+"/reports/"+string(item.ID), "", "", ""), http.StatusOK)
		if saved.Report != item.Report || saved.MemberID != item.MemberID || saved.DelegationID != item.DelegationID ||
			saved.AuthorTurnID != item.AuthorTurnID || saved.NoticeMessageID != item.NoticeMessageID || saved.CoordinatorMemberID != item.CoordinatorMemberID {
			t.Fatalf("按报告 ID 回查时正文或来源不一致 %+v", saved)
		}
	}
	for _, prefix := range []string{
		strings.Replace(path, "/channels/"+string(f.scope.ChannelID), "/channels/other", 1),
		strings.Replace(path, "/projects/"+string(f.scope.ProjectID), "/projects/other", 1),
	} {
		response[any](t, f.request("GET", prefix+"/reports", "", "", ""), 404)
		response[any](t, f.request("GET", prefix+"/reports/"+string(report.ID), "", "", ""), 404)
		response[any](t, f.request("POST", prefix+"/delegations", body, "cross-scope", ""), 404)
	}
	detail := response[domain.TaskDetails](t, f.request("GET", path, "", "", ""), 200)
	if detail.Status != domain.TaskRunning || detail.Assignment.MemberID != f.owner.ID || detail.ActiveAttemptID != owner.identity.AttemptID {
		t.Fatalf("collaboration changed task ownership: %+v", detail)
	}
	memberDelegation := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work",
		fmt.Sprintf(`{"idempotency_key":"delegate-from-owner","task_id":%q,"delegate_member_id":%q,"question":"请复核补充样本"}`, f.task.ID, f.child.ID)))
	if memberDelegation.AuthorID != f.owner.ID || memberDelegation.AuthorTurnID != owner.identity.TurnID {
		t.Fatalf("member delegation provenance = %+v", memberDelegation)
	}
	close(owner.release)
}

func TestDelegationRequiresHandbackPermission(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	child := f.child.MemberInput
	child.Tools = []domain.ToolName{domain.ToolReadTaskProgress}
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, child, key("omit handback tool")); err != nil {
		t.Fatal(err)
	}
	const question = "核对委派权限的样本"
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":%q}`, f.child.ID, question)
	w := f.request("POST", f.path()+"/delegations", body, "denied-rest-delegation", "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
		t.Errorf("REST delegation without handback permission = %d %s", w.Code, w.Body.String())
	}
	args := fmt.Sprintf(`{"idempotency_key":"denied-mcp-delegation","task_id":%q,"delegate_member_id":%q,"question":%q}`,
		f.task.ID, f.child.ID, question)
	w = f.tool(owner, domain.MemberMCPPath, "delegate_work", args)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "forbidden") {
		t.Errorf("MCP delegation without handback permission = %d %s", w.Code, w.Body.String())
	}
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request("GET", f.path()+"/delegations", "", "", ""), 200)
	if len(delegations.Items) != 0 {
		t.Errorf("rejected delegation persisted: %+v", delegations.Items)
	}
	scope := f.scope

	history, err := f.s.History(f.ctx, scope, domain.HistoryQuery{Text: question})
	if err != nil || len(history.Items) != 0 {
		t.Errorf("rejected delegation published a notice: %+v (%v)", history.Items, err)
	}
	runs, err := f.s.AgentRuns(f.ctx, scope, f.child.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 0 {
		t.Errorf("rejected delegation created a run: %+v (%v)", runs.Items, err)
	}
	if t.Failed() {
		return
	}
	child.Tools = []domain.ToolName{domain.ToolHandbackWork}
	if _, err := f.s.SaveMember(f.ctx, f.scope, f.child.ID, child, key("allow handback tool")); err != nil {
		t.Fatal(err)
	}
	delegation := response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "allowed-delegation", ""), 201)
	delegated := f.next(t)
	defer close(delegated.release)
	args = fmt.Sprintf(`{"idempotency_key":"allowed-report","task_id":%q,"delegation_id":%q,"report":"委派样本已核对"}`, f.task.ID, delegation.ID)
	report := toolResponse[domain.WorkReport](t, f.tool(delegated, domain.MemberMCPPath, "handback_work", args))
	if report.DelegationID != delegation.ID || report.MemberID != f.child.ID {
		t.Fatalf("delegation did not produce the child's report: %+v", report)
	}
	runs, err = f.s.AgentRuns(f.ctx, scope, f.child.ID, domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || runs.Items[0].ID != delegated.identity.TurnID {
		t.Fatalf("expected only the permitted delegation to run: %+v (%v)", runs.Items, err)
	}
}

func TestDelegationRequiresMCPToolRoute(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	nonInteractive := genericEvidenceDescriptor(t, root, "non-interactive", provider.TransportNonInteractive)
	nonInteractive.ID, nonInteractive.NoAccount = "non-interactive", true
	acp := nonInteractive
	acp.ID, acp.Transport = "acp-without-mcp", provider.TransportACP
	for _, providerID := range []string{nonInteractive.ID, acp.ID, "unconfigured"} {
		t.Run(providerID, func(t *testing.T) {
			f := collaborationSetup(t, false, nonInteractive, acp)
			owner := f.next(t)
			defer close(owner.release)
			member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: providerID, ProviderID: providerID,
				Tools: []domain.ToolName{domain.ToolHandbackWork}}, key(providerID))
			if err != nil {
				t.Fatal(err)
			}
			question := "核对委派样本 " + providerID
			body := fmt.Sprintf(`{"delegate_member_id":%q,"question":%q}`, member.ID, question)
			w := f.request("POST", f.path()+"/delegations", body, "deny-rest-"+providerID, "")
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
				t.Errorf("REST delegation returned HTTP %d, want 403 forbidden", w.Code)
			}
			args := fmt.Sprintf(`{"idempotency_key":%q,"task_id":%q,"delegate_member_id":%q,"question":%q}`,
				"deny-mcp-"+providerID, f.task.ID, member.ID, question)
			w = f.tool(owner, domain.MemberMCPPath, "delegate_work", args)
			rpc := response[libraryRPCResult](t, w, http.StatusOK)
			if rpc.Error.Code != 0 {
				t.Errorf("MCP delegate_work returned JSON-RPC error %d, want forbidden", rpc.Error.Code)
			} else if !rpc.Result.IsError {
				t.Error("MCP delegate_work succeeded, want forbidden")
			} else if problem := libraryToolPayload[domain.Problem](t, rpc, true); problem.Code != domain.Forbidden {
				t.Errorf("MCP delegate_work returned %s, want forbidden", problem.Code)
			}
			history, err := f.s.History(f.ctx, owner.identity.Scope, domain.HistoryQuery{Text: question})
			if err != nil || len(history.Items) != 0 {
				t.Errorf("rejected delegation published %d notices (error: %v)", len(history.Items), err)
			}
			delegations := response[domain.Page[domain.WorkDelegation]](t, f.request("GET", f.path()+"/delegations", "", "", ""), http.StatusOK)
			if len(delegations.Items) != 0 {
				t.Errorf("rejected requests persisted %d delegations", len(delegations.Items))
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				queued, err := r.WakeupQueue(100, domain.Wakeup{}, domain.WakeupProvider{ID: providerID})
				if err != nil {
					return err
				}
				runs, err := r.AgentRuns(owner.identity.Scope, member.ID, domain.PageQuery{})
				if len(queued) != 0 || len(runs.Items) != 0 {
					t.Errorf("rejected requests created %d queued wakeups and %d runs", len(queued), len(runs.Items))
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTaskLocalRunsPreserveMemberSession(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)

	scope := f.scope

	chat := func(content string) domain.MessageResult {
		return f.message(t, domain.MessageInput{
			RecipientMemberIDs: []domain.ID{f.child.ID}, Content: content}, key(content))
	}
	memberSession := func() (session domain.Session) {
		t.Helper()
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			var err error
			session, err = r.MemberSession(scope, f.child.ID, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return session
	}
	const chatContent = "普通讨论独有消息"
	initial := chat(chatContent)
	ordinary := f.next(t)
	close(ordinary.release)
	f.waitForSettled(t, ordinary.identity.TurnID)
	before := memberSession()
	if before.NativeSessionID == "" || before.ContextRevision == "" || before.DeliveredThroughSequence < initial.Message.Sequence {
		t.Fatalf("ordinary session was not established: %+v", before)
	}

	f.requestDelegation(t)
	special := f.next(t)
	if special.request.SessionID == ordinary.request.SessionID || special.request.NativeSessionID != "" ||
		special.request.CWD == ordinary.request.CWD || strings.Contains(special.request.Prompt, chatContent) {
		t.Errorf("task-local run did not isolate the provider session, directory and input: session %q, native %q, cwd %q, prompt %s",
			special.request.SessionID, special.request.NativeSessionID, special.request.CWD, special.request.Prompt)
	}
	id := special.identity
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	if whileTaskRuns := memberSession(); !reflect.DeepEqual(whileTaskRuns, before) {
		t.Errorf("task-local run changed ordinary session: before %+v, while running %+v", before, whileTaskRuns)
	}

	const resumedContent = "普通讨论续接消息"
	sent := chat(resumedContent)
	resumed := f.next(t)
	if resumed.request.SessionID != ordinary.request.SessionID || resumed.request.NativeSessionID != before.NativeSessionID ||
		resumed.identity.MemberID != f.child.ID || resumed.identity.TaskID != "" ||
		strings.Contains(resumed.request.Prompt, chatContent) || !strings.Contains(resumed.request.Prompt, resumedContent) {
		t.Errorf("ordinary conversation was not resumed: session %q, native %q, want %q and %q",
			resumed.request.SessionID, resumed.request.NativeSessionID, ordinary.request.SessionID, before.NativeSessionID)
	}
	if taskRun, err := f.s.AgentRun(f.ctx, id.TurnID); err != nil ||
		(taskRun.State != domain.RunStarting && taskRun.State != domain.RunRunning) {
		t.Fatalf("task-local run was not active alongside chat: %+v, %v", taskRun, err)
	}
	close(resumed.release)
	f.waitForSettled(t, resumed.identity.TurnID)
	afterChat := memberSession()
	if afterChat.ID != before.ID || afterChat.NativeSessionID != before.NativeSessionID ||
		afterChat.DeliveredThroughSequence < sent.Message.Sequence {
		t.Errorf("chat did not advance the original session: before %+v, after %+v", before, afterChat)
	}
	close(special.release)
	f.waitForSettled(t, id.TurnID)
	if afterTask := memberSession(); !reflect.DeepEqual(afterTask, afterChat) {
		t.Errorf("task-local completion changed ordinary session: after chat %+v, after task %+v", afterChat, afterTask)
	}
}

func (f collaborationFixture) requestDelegation(t *testing.T) {
	t.Helper()
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请核查小样本"}`, f.child.ID)
	response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "delegate", ""), 201)
}

func (f collaborationFixture) waitForSettled(t *testing.T, turn domain.ID) {
	t.Helper()
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		return run.State == domain.RunSucceeded && run.AcceptedAt != nil
	})
}

func TestTasksRejectManualVerification(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	path := channelAPI(f.scope) + "/tasks"
	for _, body := range []string{
		`{"title":"检查结果","verification_required":true}`,
		fmt.Sprintf(`{"title":"等验证","dependencies":[{"dependency_task_id":%q,"ready_when":"verified"}]}`, f.task.ID),
	} {
		if res := f.request("POST", path, body, "retired-field", ""); res.Code != http.StatusBadRequest {
			t.Fatalf("obsolete task format: %d %s", res.Code, res.Body.String())
		}
	}
	tasks := response[domain.Page[domain.Task]](t, f.request("GET", path, "", "", ""), http.StatusOK)
	if len(tasks.Items) != 1 || tasks.Items[0].ID != f.task.ID {
		t.Fatal("invalid task request created work")
	}
	for _, item := range []struct{ method, path string }{
		{"GET", f.path() + "/verification-candidates?submission_id=old"},
		{"POST", f.path() + "/verification-requests"},
		{"GET", f.path() + "/verifications"},
		{"POST", f.path() + "/verifications"},
		{"GET", f.path() + "/submissions"},
		{"POST", f.path() + "/submissions"},
		{"GET", f.path() + "/reviews"},
		{"POST", f.path() + "/reviews"},
		{"POST", "/api/v1/verifier-tools/mcp"},
	} {
		res := f.request(item.method, item.path, "", "retired-route", owner.request.MCPToken)
		if res.Code != http.StatusNotFound {
			t.Fatalf("%s %s returned HTTP %d", item.method, item.path, res.Code)
		}
	}
	for _, retired := range []struct{ tool, input string }{
		{"record_verification", `{}`},
		{"submit_result", `{"idempotency_key":"submit","summary":"旧提交"}`},
	} {
		result := response[struct{ Error struct{ Code int } }](t, f.tool(owner, domain.MemberMCPPath, retired.tool, retired.input), http.StatusOK)
		if result.Error.Code != -32602 {
			t.Fatalf("已停用的成员工具仍可调用 %s", retired.tool)
		}
	}
	f.requestDelegation(t)
	child := f.next(t)
	defer close(child.release)
	if child.identity.MemberID != f.child.ID || child.identity.TaskID != f.task.ID || !strings.HasSuffix(child.request.MCPURL, domain.MemberMCPPath) {
		t.Fatal("ordinary delegation lost the member tool route")
	}
}
