package platform_test

import (
	"context"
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

func versionAPI(scope domain.Scope, v domain.ArtifactVersion) string {
	return fmt.Sprintf("%s/artifacts/%s/versions/%s/content", channelAPI(scope), v.ArtifactID, v.ID)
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
		Objective: task.Title, Acceptance: task.Acceptance, AssigneeMemberID: member.ID, GrantIDs: grants, Status: domain.MandateActive, CreatedAt: at}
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

func slicePublish(t *testing.T, h http.Handler, f fixture, task domain.Task, label string, prior domain.ArtifactVersion) domain.ArtifactVersion {
	t.Helper()
	var version domain.ArtifactVersion
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/artifacts", domain.PublishInput{Name: "交付成果", Content: &label,
		SourceTaskID: task.ID, ArtifactID: prior.ArtifactID, ExpectedVersionID: prior.ID}, label, 201, &version)
	return version
}

func sliceSubmit(t *testing.T, h http.Handler, f fixture, task domain.Task, versions ...domain.ArtifactVersion) domain.Submission {
	t.Helper()
	worker := f.member(t, task.Title+"执行者", domain.Permanent)
	attempt := sliceAssign(t, f, task, worker, true)
	in := domain.SubmissionInput{AttemptID: attempt.ID, Summary: "上游交付"}
	for _, v := range versions {
		in.Artifacts = append(in.Artifacts, domain.ArtifactRef{ArtifactID: v.ArtifactID, VersionID: v.ID})
	}
	var out domain.Submission
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks/"+string(task.ID)+"/submissions", in, task.Title+"-submit", 201, &out)
	return out
}

func sliceGrant(source domain.Scope, _ domain.Task, member domain.Member, v domain.ArtifactVersion) map[string]any {
	in := map[string]any{"recipient_member_id": member.ID, "artifact_id": v.ArtifactID, "version_id": v.ID}
	if source.ProjectID != "" {
		in["source_project_id"], in["source_channel_id"] = source.ProjectID, source.ChannelID
	}
	return in
}

func TestArtifactReadGrantRevocationAPI(t *testing.T) {
	for _, tc := range []struct {
		name         string
		crossChannel bool
		crossProject bool
	}{{"same channel", false, false}, {"other channel", true, false}, {"other project", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			recipient := newFixture(t)
			h := sliceRoutes(t, recipient)
			source, sourceBody := recipient, domain.Scope{}
			if tc.crossChannel {
				source = sliceChannel(t, recipient, tc.crossProject)
				sourceBody = source.scope
			}
			task := sliceTask(t, h, recipient, "接收方")
			upstream := sliceTask(t, h, source, "来源")
			v := slicePublish(t, h, source, upstream, "仅分享此版本正文", domain.ArtifactVersion{})
			newer := slicePublish(t, h, source, upstream, "未授权版本正文", v)
			member := recipient.member(t, "接收成员", domain.Permanent)
			grantPath := channelAPI(recipient.scope) + "/artifact-read-grants"
			var grant domain.ArtifactReadGrant
			in := sliceGrant(sourceBody, task, member, v)
			sliceRequest(t, h, "POST", grantPath, in, "grant", 201, &grant)
			path := versionAPI(recipient.scope, v)
			q := "?read_grant_id=" + string(grant.ID)
			if tc.crossChannel {
				if body := sliceRequest(t, h, "GET", path+q, nil, "", 200, nil); !strings.Contains(body, "仅分享此版本正文") {
					t.Fatal("authorized version body was not returned")
				}
				sliceRequest(t, h, "GET", path, nil, "", 404, nil)
				sliceRequest(t, h, "GET", versionAPI(recipient.scope, newer)+q, nil, "", 404, nil)
				sliceRequest(t, h, "GET", path+"?thread_id=removed&read_grant_id="+string(grant.ID), nil, "", 400, nil)
				sliceRequest(t, h, "DELETE", channelAPI(source.scope)+"/artifact-read-grants/"+string(grant.ID), nil, "wrong-channel-revoke", 404, nil)
				sliceRequest(t, h, "POST", grantPath, sliceGrant(recipient.scope, task, member, v), "wrong source", 404, nil)
				wrongMember := source.member(t, "来源成员", domain.Permanent)
				sliceRequest(t, h, "POST", grantPath, sliceGrant(sourceBody, task, wrongMember, v), "wrong member", 404, nil)
			}
			var revoked struct {
				Status    domain.GrantStatus `json:"status"`
				RevokedAt *time.Time         `json:"revoked_at"`
			}
			revokePath := grantPath + "/" + string(grant.ID)
			first := sliceRequest(t, h, "DELETE", revokePath, nil, "revoke", 200, &revoked)
			if revoked.Status != domain.GrantRevoked || revoked.RevokedAt == nil {
				t.Fatal("revoke did not return a durable revoked status")
			}
			if first != sliceRequest(t, h, "DELETE", revokePath, nil, "revoke", 200, nil) {
				t.Fatal("retried revoke did not return the original result")
			}
			var listed domain.Page[domain.ArtifactReadGrant]
			sliceRequest(t, h, "GET", grantPath, nil, "", 200, &listed)
			if len(listed.Items) != 1 || listed.Items[0].ID != grant.ID {
				t.Fatal("list did not retain the exact revoked grant")
			}
			sliceRequest(t, h, "GET", path+q, nil, "", 404, nil)
			sliceRequest(t, h, "POST", grantPath, in, "grant", 201, nil)
			sliceRequest(t, h, "GET", path+q, nil, "", 404, nil)
			sliceRequest(t, h, "GET", versionAPI(source.scope, v), nil, "", 200, nil)
		})
	}
}

func sliceMCP(t *testing.T, h http.Handler, token string, args any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "read_artifact", "arguments": args}})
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

func sliceHoldRun(f fixture) <-chan string {
	ready := make(chan string, 4)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "stub"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		ready <- req.MCPToken
		<-ctx.Done()
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at}, nil
	}
	return ready
}

func sliceRunToken(t *testing.T, ready <-chan string) string {
	t.Helper()
	select {
	case token := <-ready:
		return token
	case <-time.After(4 * time.Second):
		t.Fatal("offline provider did not run")
		return ""
	}
}

func TestIndependentTaskNeedsGrantToReadAnotherTaskArtifact(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	source := sliceTask(t, h, f, "上游")
	v := slicePublish(t, h, f, source, "仅分享此版本正文", domain.ArtifactVersion{})
	ref := domain.ArtifactRef{ArtifactID: v.ArtifactID, VersionID: v.ID}
	task := sliceTask(t, h, f, "下游")
	member := f.member(t, "接收成员", domain.Permanent)
	sliceAssign(t, f, task, member, false)
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks/"+string(task.ID)+"/attempts", domain.AttemptInput{}, "schedule", 201, nil)
	ready := sliceHoldRun(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	token := sliceRunToken(t, ready)
	if got := sliceMCP(t, h, token, ref); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("independent task disclosed the artifact without a read grant")
	}
	var grant domain.ArtifactReadGrant
	path := channelAPI(f.scope) + "/artifact-read-grants"
	sliceRequest(t, h, "POST", path, sliceGrant(domain.Scope{}, task, member, v), "grant live", 201, &grant)
	in := domain.ToolReadArtifactInput{ArtifactRef: ref, ReadGrantID: grant.ID}
	if got := sliceMCP(t, h, token, in); !strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("active read grant did not resolve the exact artifact")
	}
	sliceRequest(t, h, "DELETE", path+"/"+string(grant.ID), nil, "revoke live", 200, nil)
	if got := sliceMCP(t, h, token, in); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("revoked grant still disclosed the artifact to a live execution")
	}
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

func TestRejectedTaskDoesNotGateIndependentStart(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	tasks := channelAPI(f.scope) + "/tasks"
	source := sliceTask(t, h, f, "核对原有数据")
	version := slicePublish(t, h, f, source, "未获授权的原始数据", domain.ArtifactVersion{})
	sub := sliceSubmit(t, h, f, source, version)
	work := sliceTask(t, h, f, "分析独立样本")
	member := f.member(t, "分析成员", domain.Permanent)
	sliceAssign(t, f, work, member, false)
	sliceRequest(t, h, "POST", tasks+"/"+string(source.ID)+"/reviews", domain.ReviewInput{
		SubmissionID: sub.ID, Outcome: domain.ReviewRejected, Reason: "数据缺失",
	}, "reject source", 201, nil)
	path := tasks + "/" + string(work.ID)
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start independent", 201, &attempt)
	run := startOfflineTask(t, f, work.ID)
	if run.identity.AttemptID != attempt.ID || run.identity.MemberID != member.ID || strings.Contains(run.request.Prompt, string(version.ID)) {
		t.Fatal("另一个任务被拒收后，独立工作未按原分派执行或引用了未授权的版本")
	}
	var page domain.Page[domain.Task]
	sliceRequest(t, h, "GET", tasks, nil, "", 200, &page)
	if len(page.Items) != 2 {
		t.Fatal("拒收后新增了返修任务")
	}
}

func TestRevokingCrossProjectGrantKeepsQueuedTaskIndependent(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	source := sliceChannel(t, f, true)
	upstream := sliceTask(t, h, source, "其他项目资料")
	v := slicePublish(t, h, source, upstream, "仅分享此版本正文", domain.ArtifactVersion{})
	work := sliceTask(t, h, f, "独立任务")
	member := f.member(t, "接收成员", domain.Permanent)
	other := f.member(t, "其他成员", domain.Permanent)
	sliceAssign(t, f, work, member, false)
	path := channelAPI(f.scope)
	grants := path + "/artifact-read-grants"
	in := sliceGrant(source.scope, work, member, v)
	var granted domain.ArtifactReadGrant
	sliceRequest(t, h, "POST", grants, in, "original grant", 201, &granted)
	var queued domain.Attempt
	sliceRequest(t, h, "POST", path+"/tasks/"+string(work.ID)+"/attempts", domain.AttemptInput{}, "schedule", 201, &queued)
	sliceRequest(t, h, "DELETE", grants+"/"+string(granted.ID), nil, "revoke before claim", 200, nil)
	ready := sliceHoldRun(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	token := sliceRunToken(t, ready)
	identity, err := f.s.AuthenticateMember(f.ctx, token)
	if err != nil || identity.AttemptID != queued.ID || identity.MemberID != member.ID {
		t.Fatal("撤销资料读取授权影响了独立任务的启动")
	}
	args := map[string]any{"artifact_id": v.ArtifactID, "version_id": v.ID, "read_grant_id": granted.ID}
	if got := sliceMCP(t, h, token, args); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("启动前撤销的跨项目授权仍可读取资料")
	}
	var active domain.ArtifactReadGrant
	sliceRequest(t, h, "POST", grants, in, "fresh grant", 201, &active)
	args["read_grant_id"] = active.ID
	if got := sliceMCP(t, h, token, args); !strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("接收成员无法通过新授权读取资料")
	}
	f.message(t, domain.MessageInput{Content: "请核对普通消息", RecipientMemberIDs: []domain.ID{other.ID}}, key("witness"))
	witness := sliceRunToken(t, ready)
	if got := sliceMCP(t, h, witness, args); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("其他成员使用了不属于自己的资料授权")
	}
	args["project_id"] = source.scope.ProjectID
	if got := sliceMCP(t, h, token, args); !strings.Contains(got, "-32602") {
		t.Fatal("运行器可覆盖资料来源项目")
	}
}
