package platform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
)

func channelAPI(scope domain.Scope) string {
	return fmt.Sprintf("/api/v1/projects/%s/channels/%s", scope.ProjectID, scope.ChannelID)
}

func sliceRoutes(t *testing.T, f fixture) http.Handler {
	t.Helper()
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: httpapi.DefaultAddress}, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return server.Handler
}

func sliceRequest(t *testing.T, h http.Handler, method, path string, body any, key string, status int, out any) string {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://"+httpapi.DefaultAddress+path, strings.NewReader(string(payload)))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", strings.ReplaceAll(key, " ", "-"))
	}
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != status {
		t.Fatalf("%s status = %d, want %d: %s", method, resp.Code, status, resp.Body)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.Body.String()
}

func sliceChannel(t *testing.T, f fixture, separateProject bool) fixture {
	t.Helper()
	project := f.scope.ProjectID
	if separateProject {
		p, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "来源项目"}, key("source project"))
		if err != nil {
			t.Fatal(err)
		}
		project = p.ID
	}
	channel, err := f.s.CreateChannel(f.ctx, project, domain.ChannelInput{Name: "来源群"}, key("source channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project, ChannelID: channel.ID}
	return f
}

func sliceTask(t *testing.T, h http.Handler, f fixture, name string) domain.Task {
	t.Helper()
	body := domain.TaskInput{Title: name}
	var task domain.Task
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks", body, name, 201, &task)
	return task
}

func sliceAssign(t *testing.T, f fixture, task domain.Task, member domain.Member, completedAttempt bool, grants ...domain.ID) domain.Attempt {
	t.Helper()
	scope := domain.Scope{ProjectID: task.ProjectID, ChannelID: task.ChannelID}
	at := time.Now().UTC()
	mandate := domain.Mandate{ID: task.ID + "-mandate", Scope: scope, TaskID: task.ID, TaskRevision: task.Revision,
		AuthorityGeneration: 1, AuthorityKind: domain.ExplicitAuthority, PolicyRevision: 1,
		Objective: task.Title, Requirement: task.Requirement, AssigneeMemberID: member.ID, GrantIDs: grants, Status: domain.MandateActive, CreatedAt: at}
	assignment := domain.Assignment{ID: task.ID + "-assignment", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID,
		TaskID: task.ID, MandateID: mandate.ID, MemberID: member.ID, Status: domain.AssignmentActive, CreatedAt: at}
	var attempt domain.Attempt
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.InsertMandate(mandate); err != nil {
			return err
		}
		if err := tx.SaveAssignment(assignment); err != nil {
			return err
		}
		stored, err := tx.Task(scope, task.ID)
		if err != nil {
			return err
		}
		task = stored.Task
		task.AssigneeMemberID = member.ID
		if completedAttempt {
			attempt = domain.Attempt{ID: task.ID + "-completed", ProjectID: scope.ProjectID, ChannelID: scope.ChannelID, TaskID: task.ID,
				TaskRevision: task.Revision, AssignmentID: assignment.ID, ActorID: domain.LocalUser, State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveAttempt(attempt); err != nil {
				return err
			}
			task.ActiveAttemptID = attempt.ID
		}
		return tx.SaveTask(task)
	}); err != nil {
		t.Fatal(err)
	}
	return attempt
}

func sliceMCP(t *testing.T, h http.Handler, token string, args domain.ToolReadAttachmentInput) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "read_attachment", "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "http://"+httpapi.DefaultAddress+domain.MemberMCPPath, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != 200 {
		t.Fatalf("MCP status = %d: %s", resp.Code, resp.Body)
	}
	return resp.Body.String()
}

func TestTaskStartUsesOnlyItsOwnAssignmentAndConstraints(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	tasks := channelAPI(f.scope) + "/tasks"
	upstream := sliceTask(t, h, f, "汇总原始样本")
	sliceAssign(t, f, upstream, f.member(t, "汇总成员", domain.Permanent), false)
	for _, condition := range []string{"submitted", "verified", "accepted"} {
		body := map[string]any{
			"title":        "登记过期依赖",
			"dependencies": []any{map[string]any{"dependency_task_id": upstream.ID, "ready_when": condition}},
		}
		sliceRequest(t, h, "POST", tasks, body, "old dependency "+condition, 400, nil)
	}
	var existing domain.Page[domain.Task]
	sliceRequest(t, h, "GET", tasks, nil, "", 200, &existing)
	if len(existing.Items) != 1 || existing.Items[0].ID != upstream.ID {
		t.Fatal("被拒绝的依赖请求创建了任务")
	}
	work := sliceTask(t, h, f, "分析用户已提供的样本")
	path := tasks + "/" + string(work.ID)
	sliceRequest(t, h, "POST", path+"/dependencies/"+string(upstream.ID)+"/rebind", map[string]any{}, "old rebind", 404, nil)
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "before assignment", 403, nil)
	member := f.member(t, "分析成员", domain.Permanent)
	sliceAssign(t, f, work, member, false)
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start", 201, &attempt)
	run := startOfflineTask(t, f, work.ID)
	if run.identity.AttemptID != attempt.ID || run.identity.MemberID != member.ID || strings.Contains(run.request.Prompt, upstream.Title) {
		t.Fatal("启动的执行与独立任务不匹配或带入了其他任务的上下文")
	}
	changes := domain.WorkInput{Content: "只汇总工作日样本", Constraint: "只汇总工作日样本"}
	sliceRequest(t, h, "POST", tasks+"/"+string(upstream.ID)+"/work-inputs", changes, "change source", 201, nil)
	var source, independent domain.TaskDetails
	sliceRequest(t, h, "GET", tasks+"/"+string(upstream.ID), nil, "", 200, &source)
	raw := sliceRequest(t, h, "GET", path, nil, "", 200, &independent)
	if source.Revision != 2 || len(source.Impacts) == 0 || independent.Revision != 1 || independent.ActiveAttemptID != attempt.ID || len(independent.Impacts) != 0 {
		t.Fatal("另一任务修改约束时影响了当前执行")
	}
	if strings.Contains(raw, `"pins":`) || strings.Contains(raw, `"dependencies":`) {
		t.Fatal("任务详情仍返回上游条件")
	}
}

func TestStoppedTaskDoesNotGateIndependentStart(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	tasks := channelAPI(f.scope) + "/tasks"
	source := sliceTask(t, h, f, "核对原有数据")
	file, err := f.s.UploadAttachment(f.ctx, f.scope, "未公开.txt", strings.NewReader("未获授权的原始数据"), "private-input")
	if err != nil {
		t.Fatal(err)
	}
	work := sliceTask(t, h, f, "分析独立样本")
	member := f.member(t, "分析成员", domain.Permanent)
	sliceAssign(t, f, work, member, false)
	if _, err := f.s.CancelTask(f.ctx, f.scope, source.ID, "不再核对", key("stop source")); err != nil {
		t.Fatal(err)
	}
	path := tasks + "/" + string(work.ID)
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start independent", 201, &attempt)
	run := startOfflineTask(t, f, work.ID)
	if run.identity.AttemptID != attempt.ID || run.identity.MemberID != member.ID || strings.Contains(run.request.Prompt, string(file.ID)) || strings.Contains(run.request.Prompt, "未获授权的原始数据") {
		t.Fatal("另一个任务停止后，独立工作未按原分派执行或引用了未授权的附件")
	}
	var page domain.Page[domain.Task]
	sliceRequest(t, h, "GET", tasks, nil, "", 200, &page)
	if len(page.Items) != 2 {
		t.Fatal("停止任务后出现了额外的任务")
	}
}

func TestOtherProjectRevocationKeepsQueuedTaskIndependent(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	source := sliceChannel(t, f, true)
	owner := source.member(t, "其他项目成员", domain.Permanent)
	grant := writeGrant(t, source, owner.ID, "source directory")
	work := sliceTask(t, h, f, "独立任务")
	member := f.member(t, "接收成员", domain.Permanent)
	sliceAssign(t, f, work, member, false)
	var queued domain.Attempt
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks/"+string(work.ID)+"/attempts", domain.AttemptInput{}, "schedule", 201, &queued)
	var revoked domain.WorkspaceGrant
	sliceRequest(t, h, "DELETE", channelAPI(source.scope)+"/workspace-grants/"+string(grant.ID), nil, "revoke before claim", 200, &revoked)
	if revoked.ID != grant.ID || revoked.Status != domain.GrantRevoked {
		t.Fatal("另一项目的授权未撤销")
	}
	run := startOfflineTask(t, f, work.ID)
	if run.identity.AttemptID != queued.ID || run.identity.MemberID != member.ID || strings.Contains(run.request.Prompt, string(grant.ID)) {
		t.Fatal("其他项目撤权影响了独立工作的分派或泄漏来源授权")
	}
}
