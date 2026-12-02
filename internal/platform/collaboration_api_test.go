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

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

const verifierMCP = "/api/v1/verifier-tools/mcp"

type taskRun struct {
	request  domain.RunRequest
	identity domain.ExecutionIdentity
	release  chan struct{}
}

type collaborationFixture struct {
	fixture
	server                    *http.Server
	owner, child, coordinator domain.Member
	task                      domain.Task
	running                   chan taskRun
}

func collaborationSetup(t *testing.T, workspaceWrite bool) collaborationFixture {
	t.Helper()
	f := collaborationFixture{fixture: newFixture(t), running: make(chan taskRun, 8)}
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
	f.task, err = f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "核查固定版本", Acceptance: "有一条可复核证据",
		AssigneeMemberID: f.owner.ID, VerificationRequired: true, WorkspaceWrite: workspaceWrite}, key("collaboration draft"))
	if err != nil {
		t.Fatal(err)
	}
	decisions := make(chan domain.Decision, 1)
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
		run := taskRun{request: req, release: make(chan struct{})}
		if !verifying {
			id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return receipt, err
			}
			run.identity = id
			if id.TaskID == "" && id.MemberID == f.owner.ID {
				ask := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "ask"}, TaskID: f.task.ID, Question: "授权这项工作"}
				result, err := f.s.CallMemberTool(ctx, id, domain.MemberCall{Name: domain.ToolProposeTaskDecision, Input: ask, PayloadSHA256: key("ask").PayloadSHA256})
				if err != nil {
					return receipt, err
				}
				decisions <- result.(domain.Decision)
				return receipt, nil
			}
		}
		f.running <- run
		select {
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
	select {
	case d := <-decisions:
		approve := 0
		_, err = f.s.AnswerDecision(f.ctx, d.ID, domain.AnswerInput{Version: d.Version, OptionIndex: &approve}, key("authorize collaboration task"))
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("未收到任务授权请求")
	}
	return f
}

func (f collaborationFixture) next(t *testing.T) taskRun {
	t.Helper()
	select {
	case run := <-f.running:
		return run
	case <-time.After(4 * time.Second):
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
	if child.identity.MemberID != f.child.ID || child.identity.TaskID != f.task.ID || child.identity.AttemptID != "" {
		t.Fatalf("child run = %+v", child.identity)
	}
	args := fmt.Sprintf(`{"idempotency_key":"report","task_id":%q,"delegation_id":%q,"report":"样本无缺失"}`, f.task.ID, created.ID)
	toolError := f.tool(child, domain.MemberMCPPath, "submit_result",
		fmt.Sprintf(`{"idempotency_key":"submit","task_id":%q,"summary":"越权提交"}`, f.task.ID))
	if !strings.Contains(toolError.Body.String(), `"isError":true`) {
		t.Fatalf("child submit = %d %s", toolError.Code, toolError.Body.String())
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
		fmt.Sprintf(`{"idempotency_key":"submit","task_id":%q,"summary":"已交付","artifacts":[%s]}`, f.task.ID, ref)))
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
	args := fmt.Sprintf(`{"idempotency_key":"submit","task_id":%q,"summary":"已交付","artifacts":%s}`, f.task.ID, artifacts)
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
