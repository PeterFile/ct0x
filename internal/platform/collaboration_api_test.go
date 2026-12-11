package platform_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	observer := f.member(t, "已退出的资料接收成员", domain.Permanent)
	if _, err := f.s.LeaveMember(f.ctx, f.scope, observer.ID, key("observer left")); err != nil {
		t.Fatal(err)
	}
	saveSource := func(text string) domain.Message {
		t.Helper()
		return f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{observer.ID}}, key(text)).Message
	}
	previousDiscussion := saveSource("约束：旧版讨论口径")
	discussion := saveSource("约束：只用脱敏数据")
	decision := saveSource("确认：保留城市字段")
	plan := saveSource("计划：未经确认的试验方案")
	chat := saveSource("这是同频道闲聊")
	sameText := saveSource(description)
	other, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "非任务来源频道"}, key("unrelated verifier scope"))
	if err != nil {
		t.Fatal(err)
	}
	foreign := f.fixture
	foreign.scope.ChannelID = other.ID
	private := foreign.message(t, domain.MessageInput{Content: "约束：其他频道的私有口径"}, key("unrelated verifier message")).Message
	seed := func(m domain.Message, kind domain.ContextFactKind, rev int64, slot int) {
		t.Helper()
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.InsertContextFact(domain.ContextFact{Scope: f.scope, Kind: kind, Content: m.Content, TaskID: f.task.ID,
				TaskRevision: 1, Revision: rev, Slot: slot, SourceMessageID: m.ID, SourceSequence: m.Sequence, ConfirmedAt: m.CreatedAt})
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed(previousDiscussion, domain.FactConstraint, 11, 1)
	seed(discussion, domain.FactConstraint, 12, 1)
	seed(decision, domain.FactDecision, 13, 2)
	seed(plan, domain.FactPlan, 14, 3)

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
	for _, want := range []string{discussion.Content, string(discussion.ID), decision.Content, string(decision.ID)} {
		if !strings.Contains(oldVerifier.request.Prompt, want) {
			t.Fatalf("initial verifier prompt lacks confirmed task context %q: %s", want, oldVerifier.request.Prompt)
		}
	}
	if strings.Contains(oldVerifier.request.Prompt, previousDiscussion.Content) {
		t.Fatalf("initial verifier received a superseded constraint: %s", oldVerifier.request.Prompt)
	}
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
	f.confirmTaskInput(t, currentOwner, latest)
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
	late := saveSource("较晚才出现的同频道无关消息")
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
	for _, want := range []string{description, f.task.Acceptance, decision.Content, string(decision.ID),
		latest.Constraint, latest.Content, string(latest.SourceMessageID)} {
		if !strings.Contains(body, want) {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("verifier prompt lacks confirmed constraints or their sources %q: %s", missing, body)
	}
	for _, excluded := range []string{previousDiscussion.Content, discussion.Content, string(discussion.ID),
		plan.Content, chat.Content, private.Content, string(private.ID), string(sameText.ID),
		oldInput.Constraint, oldInput.Content, string(oldInput.SourceMessageID), late.Content, string(late.ID),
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

func TestIndependentVerifierReceivesSealedInputsAcrossPages(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		name := "complete snapshot"
		if oversized {
			name = "required context exceeds budget"
		}
		t.Run(name, func(t *testing.T) {
			const description = "说明与约束：仅验收中国华北地区的样本"
			f := collaborationSetupWithDescription(t, false, description)
			db, err := sql.Open("sqlite", "file:"+f.databasePath+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			readQueue := func() sealedInputWakeupCounts {
				return readSealedInputWakeups(t, db, f.scope, f.task.ID)
			}
			owner := f.next(t)
			path := f.path()
			workInput := func(content, idempotency string) domain.TaskWorkInput {
				t.Helper()
				body := fmt.Sprintf(`{"content":%q}`, content)
				return response[domain.TaskWorkInput](t, f.request("POST", path+"/work-inputs", body, idempotency, ""), 201)
			}
			want := make(map[domain.ID]string)
			count, batchSize := 105, 35
			inputContent := func(i int) string { return fmt.Sprintf("任务补充第 %03d 条", i) }
			if oversized {
				count, batchSize = 10, 1
				inputContent = func(int) string { return strings.Repeat("任务证据", 600) }
			}
			for start := 0; start < count; start += batchSize {
				inputs := make([]domain.TaskWorkInput, 0, batchSize)
				for i := start; i < min(count, start+batchSize); i++ {
					input := workInput(inputContent(i), fmt.Sprintf("input-%d", i))
					inputs = append(inputs, input)
					want[input.SourceMessageID] = input.Content
				}
				end := start + len(inputs)
				before := readQueue()
				if before.pending != len(inputs) {
					t.Fatalf("inputs %d-%d: queue while the previous owner turn was still active: %+v", start+1, end, before)
				}
				previous := owner.identity.TurnID
				releasedAt := time.Now()
				close(owner.release)
				f.waitForSettled(t, previous)
				settledAt := time.Now()
				select {
				case owner = <-f.running:
				case <-time.After(4 * time.Second):
					t.Fatalf("inputs %d-%d: no owner turn after %s succeeded (release to settled %s), queue before release %+v, queue at timeout %+v",
						start+1, end, previous, settledAt.Sub(releasedAt), before, readQueue())
				}
				startedIn := time.Since(settledAt)
				if owner.identity.MemberID != f.owner.ID || owner.identity.TaskID != f.task.ID {
					t.Fatalf("inputs %d-%d reached member %s task %s, want member %s task %s",
						start+1, end, owner.identity.MemberID, owner.identity.TaskID, f.owner.ID, f.task.ID)
				}
				for _, input := range inputs {
					f.confirmTaskInput(t, owner, input)
				}
				after := readQueue()
				t.Logf("inputs %d-%d: previous %s succeeded in %s; owner %s started %s after settlement; queue before release %+v, after confirmation %+v",
					start+1, end, previous, settledAt.Sub(releasedAt), owner.identity.TurnID, startedIn, before, after)
				if after.pending != 0 || after.pendingConfirmed != 0 || after.claimed != 1 ||
					after.suppressed-before.suppressed != len(inputs)-1 {
					t.Fatalf("inputs %d-%d: confirms must retire obsolete wakeups while keeping the running claim: %+v", start+1, end, after)
				}
			}
			submissionBody := fmt.Sprintf(`{"attempt_id":%q,"summary":"华北取样结果"}`, owner.identity.AttemptID)
			sub := response[domain.Submission](t, f.request("POST", path+"/submissions", submissionBody, "submit-samples", ""), 201)
			close(owner.release)
			f.waitForSettled(t, owner.identity.TurnID)
			later := workInput("封存后收到的补充", "later-input")
			request := f.requestVerifier(sub, f.child.ID)
			if oversized {
				problem := response[struct{ Error domain.Problem }](t, request, 412)
				if problem.Error.Code != domain.PreconditionFailed || !strings.Contains(problem.Error.Message, "64 KiB") {
					t.Fatalf("oversized verification was not rejected at admission: %+v", problem)
				}
				checks := response[domain.Page[domain.Verification]](t, f.request("GET", path+"/verifications", "", "", ""), 200)
				attempts := response[domain.Page[domain.Attempt]](t, f.request("GET", path+"/attempts", "", "", ""), 200)
				if len(checks.Items) != 0 || slices.ContainsFunc(attempts.Items, func(a domain.Attempt) bool { return a.ActorID == f.child.ID }) {
					t.Fatalf("oversized verification created a request or attempt: %+v / %+v", checks.Items, attempts.Items)
				}
				return
			}
			response[domain.Verification](t, request, 201)
			verifier := f.next(t)
			defer close(verifier.release)
			req := verifier.request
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
			if snapshot.Description != description || snapshot.Acceptance != f.task.Acceptance {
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

			waitFor(t, func() bool { return readQueue().pending == 0 })
			review := fmt.Sprintf(`{"submission_id":%q,"outcome":"rejected","reason":"请处理封存后补充的要求"}`, sub.ID)
			response[domain.Review](t, f.request("POST", path+"/reviews", review, "review-samples", ""), 201)
			attempt := response[domain.Attempt](t, f.request("POST", path+"/attempts", `{}`, "continue-samples", ""), 201)
			next := f.next(t)
			defer close(next.release)
			if next.identity.MemberID != f.owner.ID || next.identity.TaskID != f.task.ID ||
				next.identity.AttemptID != attempt.ID || !strings.Contains(next.request.Prompt, later.Content) {
				t.Fatalf("post-seal input %s was not delivered to the next task-owner turn %s", later.ID, next.identity.TurnID)
			}
			f.confirmTaskInput(t, next, later)
			t.Logf("sealed submission %s kept %d exact inputs, post-seal source %s was confirmed in turn %s",
				sub.ID, len(snapshot.WorkInputs), later.SourceMessageID, next.identity.TurnID)
		})
	}
}

type sealedInputWakeupCounts struct {
	pending, pendingConfirmed, claimed, suppressed, settled int
}

func readSealedInputWakeups(t *testing.T, db *sql.DB, scope domain.Scope, task domain.ID) sealedInputWakeupCounts {
	t.Helper()
	var counts sealedInputWakeupCounts
	err := db.QueryRowContext(t.Context(), `SELECT
		COUNT(*) FILTER (WHERE w.state='pending' AND i.status='pending'),
		COUNT(*) FILTER (WHERE w.state='pending' AND i.status='consumed'),
		COUNT(*) FILTER (WHERE w.state='claimed'),
		COUNT(*) FILTER (WHERE w.state='suppressed'),
		COUNT(*) FILTER (WHERE w.state='settled')
		FROM task_work_inputs i
		JOIN deliveries d ON (d.project_id,d.channel_id,d.message_id,d.recipient_member_id)=
			(i.project_id,i.channel_id,i.source_message_id,i.worker_member_id)
		JOIN wakeups w ON w.delivery_id=d.id AND w.task_id=i.task_id AND w.assignment_id=i.assignment_id
		WHERE i.project_id=? AND i.channel_id=? AND i.task_id=? AND w.reason='task_input'`,
		scope.ProjectID, scope.ChannelID, task).Scan(&counts.pending, &counts.pendingConfirmed, &counts.claimed, &counts.suppressed, &counts.settled)
	if err != nil {
		t.Fatal(err)
	}
	return counts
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
		})
	}
}

func (f collaborationFixture) requestDelegation(t *testing.T) {
	t.Helper()
	body := fmt.Sprintf(`{"delegate_member_id":%q,"question":"请核查小样本"}`, f.child.ID)
	response[domain.WorkDelegation](t, f.request("POST", f.path()+"/delegations", body, "delegate", ""), 201)
}

func (f collaborationFixture) confirmTaskInput(t *testing.T, run taskRun, input domain.TaskWorkInput) {
	t.Helper()
	args := fmt.Sprintf(`{"idempotency_key":%q,"work_input_id":%q}`, "confirm-"+string(input.ID), input.ID)
	confirmed := toolResponse[domain.TaskWorkInput](t, f.tool(run, domain.MemberMCPPath, string(domain.ToolConfirmWorkInput), args))
	if confirmed.ID != input.ID || confirmed.Status != "consumed" {
		t.Fatalf("task input %s was not confirmed: %+v", input.ID, confirmed)
	}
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
