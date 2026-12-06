package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/provider"
)

const verifierMCP = "/api/v1/verifier-tools/mcp"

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
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查固定版本", Description: description, Acceptance: "有一条可复核证据",
		AssigneeMemberID: f.owner.ID, VerificationRequired: true, WorkspaceWrite: workspaceWrite}, key("collaboration draft"))
	if err != nil {
		t.Fatal(err)
	}
	var runCount atomic.Int64
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		native := req.NativeSessionID
		if native == "" {
			native = fmt.Sprintf("stub-%d", runCount.Add(1))
		}
		verifying := strings.HasSuffix(req.MCPURL, verifierMCP)
		event := domain.ProviderEvent{Process: &process}
		if !verifying {
			event.AcceptedAt, event.NativeSessionID = &at, native
		}
		if err := emit(event); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: native, AcceptedAt: &at, FinishedAt: &at}
		run := taskRun{request: req, release: make(chan struct{}), outcome: make(chan domain.RunState, 1)}
		if !verifying {
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return receipt, err
			}
			run.identity = id
		}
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
	f.message(t, domain.MessageInput{ThreadID: f.task.ThreadID, Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{f.owner.ID},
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
	toolError := response[libraryRPCResult](t, f.tool(child, domain.MemberMCPPath, "submit_result",
		`{"idempotency_key":"submit","summary":"越权提交"}`), http.StatusOK)
	if problem := libraryToolPayload[domain.Problem](t, toolError, true); problem.Code != domain.Forbidden {
		t.Fatalf("child submit returned %s, want forbidden", problem.Code)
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
	for _, prefix := range []string{
		strings.Replace(path, "/channels/"+string(f.scope.ChannelID), "/channels/other", 1),
		strings.Replace(path, "/projects/"+string(f.scope.ProjectID), "/projects/other", 1),
	} {
		response[any](t, f.request("GET", prefix+"/reports", "", "", ""), 404)
		response[any](t, f.request("POST", prefix+"/delegations", body, "cross-scope", ""), 404)
	}
	detail := response[domain.TaskDetails](t, f.request("GET", path, "", "", ""), 200)
	if detail.Status != domain.TaskOpen || detail.Assignment.MemberID != f.owner.ID || detail.ActiveAttemptID != owner.identity.AttemptID {
		t.Fatalf("collaboration changed task ownership: %+v", detail)
	}
	memberDelegation := toolResponse[domain.WorkDelegation](t, f.tool(owner, domain.MemberMCPPath, "delegate_work",
		fmt.Sprintf(`{"idempotency_key":"delegate-from-owner","task_id":%q,"delegate_member_id":%q,"question":"请复核补充样本"}`, f.task.ID, f.child.ID)))
	if memberDelegation.AuthorID != f.owner.ID || memberDelegation.AuthorTurnID != owner.identity.TurnID {
		t.Fatalf("member delegation provenance = %+v", memberDelegation)
	}
	close(owner.release)
}

func TestLinkedDelegationRequiresOriginalAuthority(t *testing.T) {
	f := collaborationSetup(t, false)
	firstOwner := f.next(t)
	close(firstOwner.release)
	f.waitForSettled(t, firstOwner.identity.TurnID)
	path, channel, api := f.path(), channelAPI(f.scope), f.server.Handler
	detail := response[domain.TaskDetails](t, f.request("GET", path, "", "", ""), 200)
	mandate := detail.Mandate
	if mandate == nil || mandate.ThreadID != firstOwner.identity.ThreadID || mandate.OriginMessageID == "" || len(mandate.GrantIDs) != 0 {
		t.Fatalf("expected a text mandate bound to the original topic and source: %+v", mandate)
	}
	var topic domain.MessageResult
	sliceRequest(t, api, "POST", channel+"/messages", domain.MessageInput{Content: "新话题：核查华北样本", ThreadID: f.fixtureTopic(t, "核查华北样本", "link topic").ThreadID, Routing: domain.RoutePublic}, "linked-topic", 201, &topic)
	linkedScope := topic.Message.Scope
	if linkedScope.ThreadID == mandate.ThreadID {
		t.Fatal("expected separate origin and execution topics")
	}
	sliceRequest(t, api, "POST", path+"/work-inputs", domain.WorkInput{ThreadID: linkedScope.ThreadID, Content: "在这条话题中校对样本"}, "linked-work", 201, nil)
	owner := f.next(t)
	defer close(owner.release)
	if owner.identity.Scope != linkedScope || owner.identity.MemberID != f.owner.ID || owner.identity.AttemptID == firstOwner.identity.AttemptID {
		t.Fatalf("expected a new owner attempt in the linked topic: %+v", owner.identity)
	}
	newMember := func(name string, thread domain.ID) domain.Member {
		t.Helper()
		var member domain.Member
		sliceRequest(t, api, "POST", channel+"/members", domain.MemberInput{Name: name, ProviderID: "test", Lifecycle: domain.Temporary,
			ThreadID: thread}, name, 201, &member)
		return member
	}
	originMember := newMember("仅起源话题成员", mandate.ThreadID)
	linkedMember := newMember("仅执行话题成员", linkedScope.ThreadID)
	delegatePath := path + "/delegations"
	setPreparation := func(allow bool, k string) {
		t.Helper()
		sliceRequest(t, api, "PUT", channel+"/policy?thread_id="+string(linkedScope.ThreadID), domain.PolicyInput{
			Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: allow, DiscussionBudget: 4,
		}, k, 200, nil)
	}
	input := domain.DelegationInput{DelegateMemberID: linkedMember.ID, Question: "请校对华北样本"}
	setPreparation(false, "disable-linked-preparation")
	sliceRequest(t, api, "POST", delegatePath, input, "blocked-by-execution-policy", 403, nil)
	setPreparation(true, "enable-linked-preparation")
	sliceRequest(t, api, "POST", delegatePath, domain.DelegationInput{DelegateMemberID: originMember.ID, Question: input.Question}, "origin-only", 404, nil)
	var delegation domain.WorkDelegation
	sliceRequest(t, api, "POST", delegatePath, input, "delegate-in-linked-topic", 201, &delegation)
	child := f.next(t)
	defer close(child.release)
	if delegation.Scope != linkedScope || delegation.AuthorAttemptID != owner.identity.AttemptID || child.identity.Scope != linkedScope ||
		child.identity.MemberID != linkedMember.ID || child.identity.TaskID != f.task.ID {
		t.Fatalf("delegation did not use the current owner attempt and topic: %+v, %+v", delegation, child.identity)
	}
	moveAuthority := func(thread domain.ID, k string) {
		t.Helper()
		sliceRequest(t, api, "POST", channel+"/threads/corrections", domain.ThreadCorrectionInput{MessageID: mandate.OriginMessageID, ThreadID: thread}, k, 201, nil)
	}
	moveAuthority(linkedScope.ThreadID, "move-authorization-to-execution-topic")
	events := consoleEvents(t, f.fixture, linkedScope)
	_ = drainConsoleEvents(events)
	const deniedQuestion = "纠偏后重新委派样本"
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":%q}`, f.child.ID, deniedQuestion)
	denied := f.request("POST", delegatePath, body, "after-authority-correction", "")
	if denied.Code != 412 || !strings.Contains(denied.Body.String(), `"code":"precondition_failed"`) {
		t.Errorf("REST delegation after authority correction = %d %s, want 412 precondition_failed", denied.Code, denied.Body.String())
	}
	args := fmt.Sprintf(`{"idempotency_key":"report-linked-delegation","task_id":%q,"delegation_id":%q,"report":"已校对华北样本"}`, f.task.ID, delegation.ID)
	deniedReport := f.tool(child, domain.MemberMCPPath, "handback_work", args)
	if deniedReport.Code != 200 || !strings.Contains(deniedReport.Body.String(), `"isError":true`) || !strings.Contains(deniedReport.Body.String(), "precondition_failed") {
		t.Errorf("MCP handback after authority correction = %d %s, want precondition_failed", deniedReport.Code, deniedReport.Body.String())
	}
	delegations := response[domain.Page[domain.WorkDelegation]](t, f.request("GET", delegatePath, "", "", ""), 200)
	reports := response[domain.Page[domain.WorkReport]](t, f.request("GET", path+"/reports", "", "", ""), 200)
	history := response[domain.Page[domain.Message]](t, f.request("GET", channel+"/messages?thread_id="+string(linkedScope.ThreadID), "", "", ""), 200)
	if len(delegations.Items) != 1 || delegations.Items[0].ID != delegation.ID || len(reports.Items) != 0 ||
		slices.ContainsFunc(history.Items, func(m domain.Message) bool { return m.Content == deniedQuestion }) {
		t.Errorf("rejected collaboration persisted a delegation, report, or notice: delegations=%d, reports=%d", len(delegations.Items), len(reports.Items))
	}
	if slices.ContainsFunc(drainConsoleEvents(events), func(event domain.Event) bool { return event.Type == domain.EventDelivery }) {
		t.Error("rejected collaboration published a delivery")
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		queued, err := r.WakeupQueue(20, domain.Wakeup{})
		if slices.ContainsFunc(queued, func(w domain.Wakeup) bool { return w.Scope == linkedScope && w.MemberID == f.child.ID }) {
			t.Error("rejected delegation queued a wakeup")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	moveAuthority(mandate.ThreadID, "restore-authorization-to-origin")
	report := toolResponse[domain.WorkReport](t, f.tool(child, domain.MemberMCPPath, "handback_work", args))
	if report.DelegationID != delegation.ID || report.Scope != linkedScope {
		t.Fatalf("restored authority did not permit the original delegated claim: %+v", report)
	}
}

func TestLinkedAttemptRequiresOriginalPolicy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		replaceOrigin bool
		status        int
	}{
		{"shared current policy", false, 201},
		{"origin policy replaced", true, 412},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.member(t, "文档负责人", domain.Permanent)
			api, channel := sliceRoutes(t, f), channelAPI(f.scope)
			policy := domain.PolicyInput{Tier: domain.ChatOnly, Enabled: true, AllowPreparation: true, AllowAutoText: true}
			sliceRequest(t, api, "PUT", channel+"/policy", policy, "allow-text", 200, nil)
			var request, linked domain.MessageResult
			workAPI := routeFixtureHTTP(api, fixtureRouteSpec{Intent: routeproposal.RequestWork, Goal: "写调查记录"})
			sliceRequest(t, workAPI, "POST", channel+"/messages", domain.MessageInput{Content: "请写调查记录。"}, "text-work", 201, &request)
			if request.Task == nil {
				t.Fatal("expected the channel policy to authorize the text task")
			}
			path := channel + "/tasks/" + string(request.Task.ID)
			topic := f.fixtureTopic(t, "核对调查记录", "linked policy topic")
			sliceRequest(t, api, "POST", channel+"/messages", domain.MessageInput{ThreadID: topic.ThreadID,
				Content: "话题：核对调查记录", Routing: domain.RoutePublic}, "linked-topic", 201, &linked)
			sliceRequest(t, api, "POST", path+"/work-inputs", domain.WorkInput{ThreadID: linked.Message.ThreadID, Content: "在这条话题核对调查记录"}, "linked-work", 201, nil)
			if tc.replaceOrigin {
				sliceRequest(t, api, "PUT", channel+"/policy?thread_id="+string(request.Message.ThreadID), policy, "replace-origin-policy", 200, nil)
			}
			sliceRequest(t, api, "POST", path+"/attempts", domain.AttemptInput{ThreadID: linked.Message.ThreadID}, "start-linked-attempt", tc.status, nil)
		})
	}
}

func TestDelegationRequiresHandbackPermission(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)
	child := f.child.MemberInput
	child.Tools = []domain.ToolName{domain.ToolReadArtifact}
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
	scope.ThreadID = f.task.ThreadID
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

func TestIndependentVerifierMCP(t *testing.T) {
	f := collaborationSetup(t, true)
	owner := f.next(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	response[any](t, f.request("POST", verifierMCP, ping, "", owner.request.MCPToken), 401)
	text := "仅此版本可用于验证"
	artifact := response[domain.ArtifactVersion](t, f.request("POST", strings.Split(f.path(), "/tasks/")[0]+"/artifacts",
		fmt.Sprintf(`{"name":"审查样本","content":%q,"task_id":%q}`, text, f.task.ID), "artifact", ""), 201)
	ref := fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, artifact.ArtifactID, artifact.ID)
	sub := toolResponse[domain.Submission](t, f.tool(owner, domain.MemberMCPPath, "submit_result",
		fmt.Sprintf(`{"idempotency_key":"submit","summary":"已交付","artifacts":[%s]}`, ref)))
	changed := response[domain.ArtifactVersion](t, f.request("POST", strings.Split(f.path(), "/tasks/")[0]+"/artifacts",
		fmt.Sprintf(`{"name":"审查样本","content":"另一个版本","task_id":%q,"artifact_id":%q,"expected_version_id":%q}`, f.task.ID,
			artifact.ArtifactID, artifact.ID), "next-artifact", ""), 201)
	path := f.path()
	request := func(member domain.ID, idempotency string) *httptest.ResponseRecorder {
		return f.request("POST", path+"/verification-requests",
			fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, member), idempotency, "")
	}
	response[any](t, request(f.owner.ID, "self-verification"), 403)
	pending := response[domain.Verification](t, request(f.child.ID, "request-verification"), 201)
	if pending.ID == "" || pending.TaskID != f.task.ID || pending.SubmissionID != sub.ID || pending.VerifierID != f.child.ID ||
		pending.Outcome != domain.VerificationPending {
		t.Fatalf("verification request = %+v", pending)
	}
	if retry := response[domain.Verification](t, request(f.child.ID, "request-verification"), 201); retry.ID != pending.ID {
		t.Fatalf("verification request retry = %+v", retry)
	}
	verifier := f.next(t)
	if !strings.HasSuffix(verifier.request.MCPURL, verifierMCP) || verifier.request.NativeSessionID != "" ||
		!strings.Contains(verifier.request.Prompt, string(artifact.ID)) || strings.Contains(verifier.request.Prompt, string(changed.ID)) ||
		strings.Contains(verifier.request.Prompt, "讨论此草稿") {
		t.Fatalf("verifier request does not isolate selected version: %q %s", verifier.request.MCPURL, verifier.request.Prompt)
	}
	response[any](t, f.request("POST", domain.MemberMCPPath, ping, "", verifier.request.MCPToken), 401)
	type toolList struct {
		Result struct{ Tools []struct{ Name string } }
	}
	list := response[toolList](t, f.request("POST", verifierMCP, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", verifier.request.MCPToken), 200)
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
	}
	if !reflect.DeepEqual(names, []string{"read_artifact", "record_verification"}) {
		t.Fatalf("verifier tools = %v", names)
	}
	for _, name := range []string{"submit_result", "publish_artifact", "delegate_work", "accept", "read_channel"} {
		w := f.tool(verifier, verifierMCP, name, `{}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-32602`) {
			t.Fatalf("verifier called %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	content := toolResponse[domain.ToolReadArtifactResult](t, f.tool(verifier, verifierMCP, "read_artifact", ref))
	if content.ArtifactContent == nil || content.ArtifactContent.Content != text || content.ArtifactContent.Version.ID != artifact.ID {
		t.Fatalf("pinned content = %+v", content)
	}
	wrong := f.tool(verifier, verifierMCP, "read_artifact", strings.Replace(ref, string(artifact.ID), string(changed.ID), 1))
	if !strings.Contains(wrong.Body.String(), `"isError":true`) || strings.Contains(wrong.Body.String(), "另一个版本") {
		t.Fatalf("wrong version = %d %s", wrong.Code, wrong.Body.String())
	}
	checkArgs := `{"idempotency_key":"record","outcome":"passed","evidence":"固定样本与验收条件一致"}`
	for _, field := range []string{"actor_id", "verifier_id", "task_id", "task_revision", "turn_id", "attempt_id", "submission_id", "artifacts", "grants"} {
		w := f.tool(verifier, verifierMCP, "record_verification", strings.TrimSuffix(checkArgs, "}")+fmt.Sprintf(`,%q:"forged"}`, field))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":-32602`) {
			t.Fatalf("forged %s = %d %s", field, w.Code, w.Body.String())
		}
	}
	accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
	response[any](t, f.request("POST", path+"/reviews", accept, "early-acceptance", ""), 409)
	type verification struct {
		domain.Verification
		Revision  int64                `json:"task_revision"`
		TurnID    domain.ID            `json:"turn_id"`
		AttemptID domain.ID            `json:"attempt_id"`
		RequestID domain.ID            `json:"request_id"`
		Artifacts []domain.ArtifactRef `json:"artifacts"`
	}
	result := toolResponse[verification](t, f.tool(verifier, verifierMCP, "record_verification", checkArgs))
	if !verifier.request.SingleUse || verifier.request.SessionID != result.TurnID {
		t.Errorf("verifier provider session = %q, single-use = %t, want single-use session %q", verifier.request.SessionID, verifier.request.SingleUse, result.TurnID)
	}
	if result.VerifierID != f.child.ID || result.SubmissionID != sub.ID || result.Revision != sub.TaskRevision ||
		result.RequestID != pending.ID || result.TurnID == "" || result.TurnID == owner.identity.TurnID ||
		result.AttemptID == "" || result.AttemptID == sub.AttemptID || !reflect.DeepEqual(result.Artifacts, sub.Artifacts) {
		t.Fatalf("verification provenance = %+v", result)
	}
	if retry := toolResponse[verification](t, f.tool(verifier, verifierMCP, "record_verification", checkArgs)); retry.ID != result.ID {
		t.Fatalf("verification retry = %+v", retry)
	}
	duplicate := f.tool(verifier, verifierMCP, "record_verification", strings.Replace(checkArgs, `"record"`, `"second-record"`, 1))
	if !strings.Contains(duplicate.Body.String(), `"isError":true`) || !strings.Contains(duplicate.Body.String(), "conflict") {
		t.Fatalf("second final verification = %d %s", duplicate.Code, duplicate.Body.String())
	}
	runs := response[domain.Page[domain.Attempt]](t, f.request("GET", path+"/attempts", "", "", ""), 200)
	if len(runs.Items) != 2 {
		t.Fatalf("submission and verifier attempts = %+v", runs)
	}
	detail := response[domain.TaskDetails](t, f.request("GET", path, "", "", ""), 200)
	if detail.Status != domain.TaskSubmitted || detail.CurrentSubmissionID != sub.ID || detail.ActiveAttemptID != sub.AttemptID ||
		detail.Assignment.MemberID != f.owner.ID {
		t.Fatalf("verification changed submission, task or resource owner: %+v", detail)
	}
	checks := response[domain.Page[verification]](t, f.request("GET", path+"/verifications", "", "", ""), 200)
	if len(checks.Items) != 2 || !reflect.DeepEqual(checks.Items[0], result) {
		t.Fatalf("persisted checks = %+v", checks)
	}
	check := response[domain.Review](t, f.request("POST", path+"/reviews", accept, "human-acceptance", ""), 201)
	if check.ReviewedBy != domain.LocalUser || check.SubmissionID != sub.ID {
		t.Fatalf("review = %+v", check)
	}
	t.Run("retry after human acceptance", func(t *testing.T) {
		retry := toolResponse[verification](t, f.tool(verifier, verifierMCP, "record_verification", checkArgs))
		if !reflect.DeepEqual(retry, result) {
			t.Fatalf("committed verification = %+v, retry = %+v", result, retry)
		}
	})
	newRecord := f.tool(verifier, verifierMCP, "record_verification", strings.Replace(checkArgs, `"record"`, `"new-after-acceptance"`, 1))
	if !strings.Contains(newRecord.Body.String(), `"isError":true`) || !strings.Contains(newRecord.Body.String(), "precondition_failed") {
		t.Fatalf("new verification after acceptance = %d %s", newRecord.Code, newRecord.Body.String())
	}
	changedRecord := f.tool(verifier, verifierMCP, "record_verification", strings.Replace(checkArgs, `"passed"`, `"failed"`, 1))
	if !strings.Contains(changedRecord.Body.String(), `"isError":true`) || !strings.Contains(changedRecord.Body.String(), "conflict") {
		t.Errorf("changed replay after acceptance = %d %s", changedRecord.Code, changedRecord.Body.String())
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		ownerClaims, err := r.Claims(owner.identity.TurnID)
		if err != nil {
			return err
		}
		verifierClaims, err := r.Claims(result.TurnID)
		if err != nil {
			return err
		}
		if len(ownerClaims) != 1 || ownerClaims[0].AttemptID != sub.AttemptID || len(verifierClaims) != 0 {
			t.Fatalf("owner claims = %+v, verifier claims = %+v", ownerClaims, verifierClaims)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stale := f.tool(verifier, verifierMCP, "read_artifact", ref)
	if !strings.Contains(stale.Body.String(), "precondition_failed") || strings.Contains(stale.Body.String(), text) {
		t.Fatalf("stale artifact access = %d %s", stale.Code, stale.Body.String())
	}
	close(verifier.release)
	close(owner.release)
	waitFor(t, func() bool {
		return f.tool(verifier, verifierMCP, "record_verification", checkArgs).Code == 401
	})
}

func TestIndependentVerifierReceivesCurrentConfirmedConstraints(t *testing.T) {
	const description = "补充约束：手动核准城市列"
	f := collaborationSetupWithDescription(t, false, description)
	owner := f.next(t)
	path := f.path()
	artifactsPath := strings.Split(path, "/tasks/")[0] + "/artifacts"
	public := func(thread domain.ID, text string) domain.Message {
		return f.message(t, domain.MessageInput{ThreadID: thread, Routing: domain.RoutePublic, Content: text}, key(text)).Message
	}
	previousDiscussion := public(f.task.ThreadID, "约束：旧版讨论口径")
	discussion := public(f.task.ThreadID, "约束：只用脱敏数据")
	decision := public(f.task.ThreadID, "确认：保留城市字段")
	plan := public(f.task.ThreadID, "计划：未经确认的试验方案")
	chat := public(f.task.ThreadID, "这是同话题闲聊")
	otherThread := f.fixtureTopic(t, "另一个测试话题", "unrelated verifier scope").ThreadID
	if otherThread == f.task.ThreadID {
		t.Fatal("unrelated topic shares the task thread")
	}
	private := public(otherThread, "约束：其他话题的私有口径")
	sameText := public(f.task.ThreadID, description)
	f.seedThreadFact(t, previousDiscussion, domain.ThreadConstraint, 1)
	f.seedThreadFact(t, discussion, domain.ThreadConstraint, 1)
	f.seedThreadFact(t, decision, domain.ThreadDecision, 2)
	f.seedThreadFact(t, plan, domain.ThreadPlan, 3)
	f.seedThreadFact(t, private, domain.ThreadConstraint, 1)
	f.seedThreadFact(t, sameText, domain.ThreadConstraint, 4)
	correctFactSource(t, f.fixture, sameText, private.Scope)

	publish := func(text string, previous domain.ArtifactRef) domain.ArtifactVersion {
		body := fmt.Sprintf(`{"name":"城市样本","content":%q,"task_id":%q,"artifact_id":%q,"expected_version_id":%q}`,
			text, f.task.ID, previous.ArtifactID, previous.VersionID)
		return response[domain.ArtifactVersion](t, f.request("POST", artifactsPath, body, "publish-"+string(previous.VersionID), ""), 201)
	}
	request := func(sub domain.Submission, requestKey string) domain.Verification {
		body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, f.child.ID)
		return response[domain.Verification](t, f.request("POST", path+"/verification-requests", body, requestKey, ""), 201)
	}
	readArgs := func(ref domain.ArtifactRef) string {
		return fmt.Sprintf(`{"artifact_id":%q,"version_id":%q}`, ref.ArtifactID, ref.VersionID)
	}
	checkArtifact := func(run taskRun, ref domain.ArtifactRef, expected string) {
		t.Helper()
		read := toolResponse[domain.ToolReadArtifactResult](t, f.tool(run, verifierMCP, "read_artifact", readArgs(ref)))
		if read.ArtifactContent == nil || read.ArtifactContent.Version.ID != ref.VersionID || read.ArtifactContent.Content != expected {
			t.Fatalf("unexpected submitted content: %+v", read.ArtifactContent)
		}
	}
	accept := func(sub domain.Submission, reviewKey string, status int) {
		t.Helper()
		body := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
		response[any](t, f.request("POST", path+"/reviews", body, reviewKey, ""), status)
	}

	const oldContent = "初版脱敏样本：上海"
	initial := publish(oldContent, domain.ArtifactRef{})
	initialRef := domain.ArtifactRef{ArtifactID: initial.ArtifactID, VersionID: initial.ID}
	oldSub := f.submitForVerification(t, owner, []domain.ArtifactRef{initialRef})
	request(oldSub, "verify-initial-revision")
	oldVerifier := f.next(t)
	checkArtifact(oldVerifier, initialRef, oldContent)
	oldResult := toolResponse[domain.Verification](t, f.tool(oldVerifier, verifierMCP, "record_verification",
		`{"idempotency_key":"old-result","outcome":"passed","evidence":"已核对初版脱敏样本"}`))

	oldInput := response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs",
		`{"content":"已被替换的任务输入","constraint":"选用华东样本"}`, "intermediate-constraint", ""), 201)
	latest := response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs",
		`{"content":"请核对北京和河北两行","constraint":"仅限华北样本","constraint_mode":"replace"}`, "current-constraint", ""), 201)
	if latest.TaskRevision != oldSub.TaskRevision+2 {
		t.Fatalf("task revision after changes = %d, initial submission revision was %d", latest.TaskRevision, oldSub.TaskRevision)
	}
	staleRead := f.tool(oldVerifier, verifierMCP, "read_artifact", readArgs(initialRef))
	staleRecord := f.tool(oldVerifier, verifierMCP, "record_verification",
		`{"idempotency_key":"stale-result","outcome":"passed","evidence":"使用旧版约束"}`)
	if !strings.Contains(staleRead.Body.String(), "precondition_failed") || strings.Contains(staleRead.Body.String(), oldContent) ||
		!strings.Contains(staleRecord.Body.String(), "precondition_failed") {
		t.Fatalf("outdated verifier still had access: %s %s", staleRead.Body.String(), staleRecord.Body.String())
	}
	accept(oldSub, "review-superseded-submission", 412)
	close(oldVerifier.release)
	close(owner.release)

	currentOwner := f.next(t)
	if currentOwner.identity.MemberID != f.owner.ID || currentOwner.identity.AttemptID == owner.identity.AttemptID {
		t.Fatalf("expected a new owner attempt: %+v", currentOwner.identity)
	}
	const pinnedContent = "华北脱敏样本：北京、河北"
	version := publish(pinnedContent, initialRef)
	currentRef := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	currentSub := f.submitForVerification(t, currentOwner, []domain.ArtifactRef{currentRef})
	close(currentOwner.release)
	f.waitForSettled(t, currentOwner.identity.TurnID)
	inputs := response[domain.Page[domain.TaskWorkInput]](t, f.request("GET", path+"/work-inputs", "", "", ""), 200)
	if !slices.ContainsFunc(inputs.Items, func(input domain.TaskWorkInput) bool {
		return input.ID == latest.ID && input.Status == "consumed"
	}) {
		t.Fatalf("current task input was not consumed by the owner attempt: %+v", inputs.Items)
	}
	moved := response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs",
		`{"content":"已经纠偏到其他话题的原文"}`, "input-to-correct", ""), 201)
	if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: moved.SourceMessageID, ThreadID: otherThread},
		key("correct task input source")); err != nil {
		t.Fatal(err)
	}
	later := publish("未提交的最新版本：上海", currentRef)
	accept(currentSub, "review-with-old-evidence", 409)
	requested := request(currentSub, "verify-current-revision")
	verifier := f.next(t)
	defer close(verifier.release)
	_, body, _ := strings.Cut(verifier.request.Prompt, "\n")
	var snapshot struct {
		TaskRevision int64                `json:"task_revision"`
		SubmissionID domain.ID            `json:"submission_id"`
		Artifacts    []domain.ArtifactRef `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil || snapshot.TaskRevision != latest.TaskRevision ||
		snapshot.SubmissionID != currentSub.ID || !slices.Equal(snapshot.Artifacts, []domain.ArtifactRef{currentRef}) {
		t.Fatalf("verifier snapshot = %s (%v)", body, err)
	}
	var missing []string
	for _, want := range []string{description, f.task.Acceptance, discussion.Content, string(discussion.ID), decision.Content, string(decision.ID),
		latest.Constraint, latest.Content, string(latest.SourceMessageID)} {
		if !strings.Contains(body, want) {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("verifier prompt lacks confirmed constraints or their sources %q: %s", missing, body)
	}
	for _, excluded := range []string{previousDiscussion.Content, plan.Content, chat.Content, private.Content, string(private.ID), string(sameText.ID),
		oldInput.Constraint, oldInput.Content, string(oldInput.SourceMessageID), moved.Content, string(moved.SourceMessageID),
		string(initial.ID), string(later.ID)} {
		if strings.Contains(body, excluded) {
			t.Fatalf("verifier prompt includes unrelated or superseded material %q: %s", excluded, body)
		}
	}
	checkArtifact(verifier, currentRef, pinnedContent)
	wrong := f.tool(verifier, verifierMCP, "read_artifact", readArgs(domain.ArtifactRef{ArtifactID: later.ArtifactID, VersionID: later.ID}))
	if !strings.Contains(wrong.Body.String(), "forbidden") || strings.Contains(wrong.Body.String(), "未提交的最新版本") {
		t.Fatalf("verifier read an unsubmitted version: %s", wrong.Body.String())
	}
	result := toolResponse[domain.Verification](t, f.tool(verifier, verifierMCP, "record_verification",
		`{"idempotency_key":"current-result","outcome":"passed","evidence":"已核对固定版本仅含脱敏的北京和河北样本"}`))
	if result.TaskRevision != latest.TaskRevision || result.SubmissionID != currentSub.ID || result.RequestID != requested.ID ||
		!slices.Equal(result.Artifacts, []domain.ArtifactRef{currentRef}) {
		t.Fatalf("recorded evidence is not bound to the verified revision and artifact: %+v", result)
	}
	checks := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), 200)
	if !slices.ContainsFunc(checks.Items, func(check domain.Verification) bool {
		return check.ID == oldResult.ID && check.TaskRevision == oldSub.TaskRevision && check.Outcome == domain.VerificationPassed
	}) {
		t.Fatalf("earlier verification was not retained as history: %+v", checks.Items)
	}
	accept(currentSub, "review-verified-current-submission", 201)
}

func TestIndependentVerifierUsesSubmittedAttemptThread(t *testing.T) {
	f := collaborationSetup(t, false)
	path := f.path()
	a := f.task.ThreadID
	public := func(thread domain.ID, content string) domain.Message {
		return f.message(t, domain.MessageInput{ThreadID: thread, Content: content, Routing: domain.RoutePublic}, key(content)).Message
	}
	rootConstraint := public(a, "约束：起源话题只讨论华东样本")
	rootChat := public(a, "起源话题的闲聊")
	b := f.fixtureTopic(t, "华北样本交付", "northern sample submission").ThreadID
	if b == a {
		t.Fatal("the submitted revision must execute in a different topic")
	}
	scopeA, scopeB := f.scope, f.scope
	scopeA.ThreadID, scopeB.ThreadID = a, b
	if _, err := f.s.SavePolicy(f.ctx, scopeB, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true},
		key("linked topic policy")); err != nil {
		t.Fatal(err)
	}
	topicChat := public(b, "交付话题中无关的闲聊")
	topicPlan := public(b, "计划：尚未确认的取样方案")
	topicDecision := public(b, "确认：报告要保留城市列")
	f.seedThreadFact(t, rootConstraint, domain.ThreadConstraint, 1)
	f.seedThreadFact(t, topicPlan, domain.ThreadPlan, 3)
	f.seedThreadFact(t, topicDecision, domain.ThreadDecision, 2)
	addInput := func(thread domain.ID, content, constraint, k string) domain.TaskWorkInput {
		t.Helper()
		input := domain.WorkInput{ThreadID: thread, Content: content, Constraint: constraint}
		if constraint != "" {
			input.ConstraintMode = domain.ReplaceWorkConstraint
		}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs", string(body), k, ""), 201)
	}
	request := func(sub domain.Submission, k string) domain.Verification {
		t.Helper()
		body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, f.child.ID)
		return response[domain.Verification](t, f.request("POST", path+"/verification-requests", body, k, ""), 201)
	}
	record := func(run taskRun, k string) *httptest.ResponseRecorder {
		return f.tool(run, verifierMCP, "record_verification", fmt.Sprintf(`{"idempotency_key":%q,"outcome":"passed","evidence":"已核对提交的样本及本版约束"}`, k))
	}
	review := func(sub domain.Submission, k string, status int) domain.Review {
		t.Helper()
		body := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
		return response[domain.Review](t, f.request("POST", path+"/reviews", body, k, ""), status)
	}

	firstOwner := f.next(t)
	first := f.submitForVerification(t, firstOwner, []domain.ArtifactRef{})
	request(first, "verify-first-topic")
	firstVerifier := f.next(t)
	toolResponse[domain.Verification](t, record(firstVerifier, "first-pass"))

	superseded := addInput(b, "已被替换的旧任务输入", "先看天津样本", "superseded-input")
	const constraint = "约束：只使用北京和河北的样本"
	currentConstraint := addInput(b, constraint, constraint, "current-linked-constraint")
	selected := addInput(b, "本版补充输入：逐行核对北京和河北", "", "selected-input")
	rootInput := addInput(a, "起源话题中未选入交付的工作输入", "", "root-input")
	if selected.TaskRevision != first.TaskRevision+2 || selected.TaskRevision != rootInput.TaskRevision {
		t.Fatalf("linked chat did not revise the task: first=%d, B=%d, A=%d", first.TaskRevision, selected.TaskRevision, rootInput.TaskRevision)
	}
	if rejected := record(firstVerifier, "stale-pass"); !strings.Contains(rejected.Body.String(), "precondition_failed") {
		t.Fatalf("stale verifier still able to record a result: %d %s", rejected.Code, rejected.Body.String())
	}
	review(first, "review-superseded-submission", 412)
	close(firstVerifier.release)
	close(firstOwner.release)

	owner := f.next(t)
	if owner.identity.ThreadID != b || owner.identity.MemberID != f.owner.ID || owner.identity.AttemptID == first.AttemptID ||
		!strings.Contains(owner.request.Prompt, constraint) || !strings.Contains(owner.request.Prompt, selected.Content) {
		t.Fatalf("owner did not execute the revised work in the linked topic: %+v\n%s", owner.identity, owner.request.Prompt)
	}
	current := f.submitForVerification(t, owner, []domain.ArtifactRef{})
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	review(current, "review-with-old-pass", 409)

	newVerifier := func(name string, thread domain.Scope) domain.Member {
		t.Helper()
		member, err := f.s.SaveMember(f.ctx, thread, "", domain.MemberInput{
			Name: name, ProviderID: "test", Lifecycle: domain.Temporary,
		}, key(name))
		if err != nil {
			t.Fatal(err)
		}
		return member
	}
	originVerifier := newVerifier("仅起源话题验证成员", scopeA)
	linkedVerifier := newVerifier("仅交付话题验证成员", scopeB)
	candidatesPath := path + "/verification-candidates?submission_id="
	response[any](t, f.request("GET", candidatesPath+string(first.ID), "", "", ""), 412)
	candidatesPath += string(current.ID)
	for _, suffix := range []string{"", "&thread_id=" + string(scopeB.ThreadID)} {
		candidates := response[domain.Page[domain.Member]](t, f.request("GET", candidatesPath+suffix, "", "", ""), 200)
		has := func(id domain.ID) bool {
			return slices.ContainsFunc(candidates.Items, func(member domain.Member) bool { return member.ID == id })
		}
		if !has(linkedVerifier.ID) || has(originVerifier.ID) {
			t.Errorf("verifier candidates outside submitted topic: %+v", candidates.Items)
		}
	}
	response[any](t, f.request("GET", candidatesPath+"&thread_id="+string(scopeA.ThreadID), "", "", ""), 404)

	pending := request(current, "verify-linked-submission")
	verifier := f.next(t)
	defer close(verifier.release)
	_, body, _ := strings.Cut(verifier.request.Prompt, "\n")
	var packet struct {
		SubmissionID domain.ID `json:"submission_id"`
		TaskRevision int64     `json:"task_revision"`
		Summary      string    `json:"summary"`
	}
	if err := json.Unmarshal([]byte(body), &packet); err != nil || packet.SubmissionID != current.ID ||
		packet.TaskRevision != selected.TaskRevision || packet.Summary != current.Summary {
		t.Fatalf("work packet did not identify the saved submission: %s (%v)", body, err)
	}
	for _, want := range []string{constraint, string(currentConstraint.SourceMessageID), selected.Content, string(selected.SourceMessageID),
		topicDecision.Content, string(topicDecision.ID)} {
		if !strings.Contains(body, want) {
			t.Errorf("verifier packet missing linked work %q: %s", want, body)
		}
	}
	for _, exclude := range []string{rootConstraint.Content, rootChat.Content, rootInput.Content, topicChat.Content, topicPlan.Content,
		superseded.Content, superseded.Constraint} {
		if strings.Contains(body, exclude) {
			t.Errorf("verifier packet includes unrelated or superseded work %q: %s", exclude, body)
		}
	}
	if t.Failed() {
		return
	}
	identity, err := f.s.AuthenticateVerifier(f.ctx, verifier.request.MCPToken)
	if err != nil || identity.Scope != scopeB || identity.MemberID != f.child.ID {
		t.Fatalf("verifier was not bound to the submitted execution scope and member: %+v %s %v", identity.Scope, identity.MemberID, err)
	}
	rootVerifier, err := f.s.SaveMember(f.ctx, scopeA, "", domain.MemberInput{Name: "仅起源话题的验证者", ProviderID: "test",
		Lifecycle: domain.Temporary}, key("root-only verifier"))
	if err != nil {
		t.Fatal(err)
	}
	response[any](t, f.requestVerifier(current, rootVerifier.ID), 404)
	detail := response[domain.TaskDetails](t, f.request("GET", path, "", "", ""), 200)
	if detail.Mandate == nil || detail.Mandate.OriginMessageID == "" {
		t.Fatal("linked work must retain its original authorization source")
	}
	moveAuthorization := func(thread domain.ID, k string) {
		t.Helper()
		if _, err := f.s.CorrectThread(f.ctx, f.scope,
			domain.ThreadCorrectionInput{MessageID: detail.Mandate.OriginMessageID, ThreadID: thread}, key(k)); err != nil {
			t.Fatal(err)
		}
	}
	moveAuthorization(b, "correct original authorization")
	response[any](t, f.requestVerifier(current, f.child.ID), 412)
	if rejected := record(verifier, "pass-after-authority-correction"); !strings.Contains(rejected.Body.String(), "precondition_failed") {
		t.Fatalf("verifier still used the displaced authority: %d %s", rejected.Code, rejected.Body.String())
	}
	moveAuthorization(a, "restore original authorization location")
	passed := toolResponse[domain.Verification](t, record(verifier, "linked-pass"))
	if passed.SubmissionID != current.ID || passed.TaskRevision != current.TaskRevision || passed.RequestID != pending.ID ||
		passed.VerifierID != f.child.ID || passed.AttemptID == current.AttemptID || passed.TurnID == owner.identity.TurnID ||
		passed.Outcome != domain.VerificationPassed {
		t.Fatalf("verification receipt did not bind independent evidence to the current submission: %+v", passed)
	}
	accepted := review(current, "review-verified-linked-submission", 201)
	if accepted.SubmissionID != current.ID || accepted.TaskRevision != current.TaskRevision || accepted.ReviewedBy != domain.LocalUser ||
		accepted.Outcome != domain.ReviewAccepted {
		t.Fatalf("review did not bind the local user's decision to the current submission: %+v", accepted)
	}
}

func TestIndependentVerifierReceivesSealedInputsAcrossPages(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		name := "complete snapshot"
		if oversized {
			name = "required context exceeds budget"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			h := sliceRoutes(t, f)
			const description = "说明与约束：仅验收中国华北地区的样本"
			const acceptance = "符合说明中的地区范围"
			channel := channelAPI(f.scope)
			var task domain.Task
			sliceRequest(t, h, "POST", channel+"/tasks", domain.TaskInput{Title: "验收区域样本", Description: description,
				Acceptance: acceptance, VerificationRequired: true}, "create task", 201, &task)
			attempt := sliceAssign(t, f, task, f.member(t, "原执行者", domain.Permanent), true)
			verifier := f.member(t, "独立验证者", domain.Permanent)
			path := channel + "/tasks/" + string(task.ID)
			workInput := func(content, idempotency string) domain.TaskWorkInput {
				var result domain.TaskWorkInput
				sliceRequest(t, h, "POST", path+"/work-inputs", domain.WorkInput{Content: content}, idempotency, 201, &result)
				return result
			}
			want := make(map[domain.ID]string)
			if oversized {
				for i := range 10 {
					workInput(strings.Repeat("任务证据", 600), fmt.Sprintf("large-input-%d", i))
				}
			} else {
				for i := range 105 {
					input := workInput(fmt.Sprintf("任务补充第 %03d 条", i), fmt.Sprintf("input-%d", i))
					want[input.SourceMessageID] = input.Content
				}
			}
			var sub domain.Submission
			sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: "华北取样结果"},
				"submit samples", 201, &sub)
			later := workInput("封存后收到的补充", "later input")
			request := domain.VerificationRequestInput{SubmissionID: sub.ID, VerifierMemberID: verifier.ID}
			if oversized {
				var problem struct{ Error domain.Problem }
				sliceRequest(t, h, "POST", path+"/verification-requests", request, "request verification", 412, &problem)
				if problem.Error.Code != domain.PreconditionFailed || !strings.Contains(problem.Error.Message, "64 KiB") {
					t.Fatalf("oversized verification was not rejected at admission: %+v", problem)
				}
				var checks domain.Page[domain.Verification]
				sliceRequest(t, h, "GET", path+"/verifications", nil, "", 200, &checks)
				var attempts domain.Page[domain.Attempt]
				sliceRequest(t, h, "GET", path+"/attempts", nil, "", 200, &attempts)
				if len(checks.Items) != 0 || slices.ContainsFunc(attempts.Items, func(a domain.Attempt) bool { return a.ActorID == verifier.ID }) {
					t.Fatalf("oversized verification created a request or attempt: %+v / %+v", checks.Items, attempts.Items)
				}
				return
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			sliceRequest(t, h, "POST", path+"/verification-requests", request, "request verification", 201, nil)
			var req domain.RunRequest
			select {
			case req = <-f.p.runs:
			case <-time.After(20 * time.Second):
				t.Fatal("verifier did not start for the submitted work inputs")
			}
			_, body, _ := strings.Cut(req.Prompt, "\n")
			var snapshot struct {
				Description  string    `json:"description"`
				Acceptance   string    `json:"acceptance"`
				SubmissionID domain.ID `json:"submission_id"`
				TaskRevision int64     `json:"task_revision"`
				WorkInputs   []struct {
					SourceMessageID domain.ID `json:"source_message_id"`
					SourceSequence  int64     `json:"source_sequence"`
					Content         string    `json:"content"`
				} `json:"work_inputs"`
			}
			if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.Description != description || snapshot.Acceptance != acceptance {
				t.Errorf("verifier description = %q, acceptance = %q", snapshot.Description, snapshot.Acceptance)
			}
			if snapshot.SubmissionID != sub.ID || snapshot.TaskRevision != sub.TaskRevision || !strings.HasSuffix(req.MCPURL, verifierMCP) {
				t.Errorf("request not bound to sealed submission %s at revision %d", sub.ID, sub.TaskRevision)
			}
			if len(snapshot.WorkInputs) != len(want) {
				t.Errorf("verifier received %d work inputs, want all %d", len(snapshot.WorkInputs), len(want))
			}
			for _, input := range snapshot.WorkInputs {
				if input.SourceMessageID == later.SourceMessageID {
					t.Error("verifier received a work input added after submission")
					continue
				}
				if want[input.SourceMessageID] != input.Content || input.SourceSequence <= 0 {
					t.Errorf("verifier received an unexpected work input: %+v", input)
				}
				delete(want, input.SourceMessageID)
			}
			if len(want) != 0 {
				t.Errorf("verifier omitted %d exact source messages", len(want))
			}
		})
	}
}

func TestVerifierEligibilityUsesEveryPinnedArtifactAuthor(t *testing.T) {
	for _, pinAuthoredVersion := range []bool{true, false} {
		name := "authored version unpinned"
		if pinAuthoredVersion {
			name = "authored version pinned"
		}
		t.Run(name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)
			f.requestDelegation(t)
			child := f.next(t)
			var authored []domain.ArtifactVersion
			for _, name := range []string{"样本甲", "样本乙"} {
				v := toolResponse[domain.ArtifactVersion](t, f.tool(child, domain.MemberMCPPath, "publish_artifact",
					fmt.Sprintf(`{"idempotency_key":%q,"name":%q,"content":"协作成果"}`, name, name)))
				if v.AuthorID != f.child.ID || v.SourceTaskID != f.task.ID {
					t.Fatalf("published version provenance = %+v", v)
				}
				authored = append(authored, v)
			}
			close(child.release)
			slices.SortFunc(authored, func(a, b domain.ArtifactVersion) int {
				return strings.Compare(string(a.ArtifactID), string(b.ArtifactID))
			})
			artifactsPath := strings.Split(f.path(), "/tasks/")[0] + "/artifacts"
			var current []domain.ArtifactVersion
			for i, v := range authored {
				body := fmt.Sprintf(`{"name":"订正的样本","content":"人类订正","task_id":%q,"artifact_id":%q,"expected_version_id":%q}`, f.task.ID, v.ArtifactID, v.ID)
				current = append(current, response[domain.ArtifactVersion](t, f.request("POST", artifactsPath, body, fmt.Sprintf("revise-%d", i), ""), 201))
			}
			second := current[1]
			if pinAuthoredVersion {
				second = authored[1]
			}
			sub := f.submitForVerification(t, owner, []domain.ArtifactRef{
				{ArtifactID: current[0].ArtifactID, VersionID: current[0].ID},
				{ArtifactID: second.ArtifactID, VersionID: second.ID},
			})
			unsupported, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{
				Name: "未启用验证工具的成员", ProviderID: "without-verifier-tools",
			}, key("unsupported verifier"))
			if err != nil {
				t.Fatal(err)
			}
			response[any](t, f.requestVerifier(sub, unsupported.ID), 403)
			candidates := response[domain.Page[domain.Member]](t, f.request("GET",
				f.path()+"/verification-candidates?submission_id="+string(sub.ID), "", "", ""), 200)
			want := []domain.ID{f.coordinator.ID}
			if !pinAuthoredVersion {
				want = append(want, f.child.ID)
			}
			got := make([]domain.ID, 0, len(candidates.Items))
			for _, candidate := range candidates.Items {
				got = append(got, candidate.ID)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("verifier candidates = %v, want %v", got, want)
			}
			w := f.requestVerifier(sub, f.child.ID)
			if pinAuthoredVersion {
				if w.Code != 403 {
					t.Errorf("contributor requesting verification = %d, want 403", w.Code)
				}
				checks := response[domain.Page[domain.Verification]](t, f.request("GET", f.path()+"/verifications", "", "", ""), 200)
				if len(checks.Items) != 0 {
					t.Errorf("ineligible verifier created a request: %+v", checks)
				}
				w = f.requestVerifier(sub, f.coordinator.ID)
			}
			pending := response[domain.Verification](t, w, 201)
			if pending.SubmissionID != sub.ID || pending.Outcome != domain.VerificationPending {
				t.Fatalf("verification request = %+v", pending)
			}
			if pinAuthoredVersion {
				previous := pending
				previous.ID, previous.RequestID, previous.VerifierID = "previous-request", "previous-request", f.child.ID
				previous.TurnID, previous.AttemptID = child.identity.TurnID, child.identity.AttemptID
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
					p, err := tx.Policy(f.scope)
					if err != nil {
						return err
					}
					previous.PolicyID = p.ID
					if err := tx.InsertVerification(f.scope, previous); err != nil {
						return err
					}
					previous.ID, previous.Outcome, previous.Evidence = "previous-result", domain.VerificationPassed, "旧版本的通过记录"
					return tx.InsertVerification(f.scope, previous)
				}); err != nil {
					t.Fatal(err)
				}
				accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, sub.ID)
				response[any](t, f.request("POST", f.path()+"/reviews", accept, "accept-after-contributor-check", ""), 409)
			}
		})
	}
}

func TestTaskLocalRunsPreserveMemberSession(t *testing.T) {
	for _, name := range []string{"delegation", "verification"} {
		t.Run(name, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)

			scope := f.scope
			scope.ThreadID = f.task.ThreadID
			chat := func(content string) domain.MessageResult {
				return f.message(t, domain.MessageInput{ThreadID: scope.ThreadID, Routing: domain.RouteDirect,
					RecipientMemberIDs: []domain.ID{f.child.ID}, Content: content}, key(content))
			}
			memberSession := func() (session domain.Session) {
				t.Helper()
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					var err error
					session, err = r.MemberSession(scope, f.child.ID)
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

			if name == "delegation" {
				f.requestDelegation(t)
			} else {
				sub := f.submitForVerification(t, owner, []domain.ArtifactRef{})
				response[domain.Verification](t, f.requestVerifier(sub, f.child.ID), 201)
			}
			special := f.next(t)
			if special.request.SessionID == ordinary.request.SessionID || special.request.NativeSessionID != "" ||
				special.request.CWD == ordinary.request.CWD || strings.Contains(special.request.Prompt, chatContent) {
				t.Errorf("task-local run did not isolate the provider session, directory and input: session %q, native %q, cwd %q, prompt %s",
					special.request.SessionID, special.request.NativeSessionID, special.request.CWD, special.request.Prompt)
			}
			id := special.identity
			if name == "verification" {
				var err error
				id, err = f.s.AuthenticateVerifier(f.ctx, special.request.MCPToken)
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.s.CompactSession(f.ctx, scope, before.ID, key("compact during task-local run")); !errors.Is(err, domain.Conflict) {
				t.Fatalf("active task-local run did not hold the member session lock: %v", err)
			}
			close(special.release)
			f.waitForSettled(t, id.TurnID)
			after := memberSession()
			if after.ID != before.ID || after.NativeSessionID != before.NativeSessionID || after.ContextRevision != before.ContextRevision ||
				after.DeliveredThroughSequence != before.DeliveredThroughSequence {
				t.Errorf("task-local run changed ordinary session: before %+v, after %+v", before, after)
			}

			chat("普通讨论续接消息")
			resumed := f.next(t)
			close(resumed.release)
			if resumed.request.SessionID != ordinary.request.SessionID || resumed.request.NativeSessionID != before.NativeSessionID ||
				strings.Contains(resumed.request.Prompt, chatContent) || !strings.Contains(resumed.request.Prompt, "普通讨论续接消息") {
				t.Errorf("ordinary conversation was not resumed: session %q, native %q, want %q and %q",
					resumed.request.SessionID, resumed.request.NativeSessionID, ordinary.request.SessionID, before.NativeSessionID)
			}
		})
	}
}

func (f collaborationFixture) requestDelegation(t *testing.T) {
	t.Helper()
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请核查小样本"}`, f.child.ID)
	response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "delegate", ""), 201)
}

func (f collaborationFixture) submitForVerification(t *testing.T, owner taskRun, refs []domain.ArtifactRef) domain.Submission {
	t.Helper()
	artifacts, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	args := fmt.Sprintf(`{"idempotency_key":"submit","summary":"已交付","artifacts":%s}`, artifacts)
	return toolResponse[domain.Submission](t, f.tool(owner, domain.MemberMCPPath, "submit_result", args))
}

func (f collaborationFixture) requestVerifier(sub domain.Submission, member domain.ID) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"submission_id":%q,"verifier_member_id":%q}`, sub.ID, member)
	return f.request("POST", f.path()+"/verification-requests", body, "verification-"+string(member), "")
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
