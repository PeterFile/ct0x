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

func sliceTask(t *testing.T, h http.Handler, f fixture, name string, dep any) domain.Task {
	t.Helper()
	body := map[string]any{"title": name, "acceptance": "核对交付"}
	if dep != nil {
		body["dependencies"] = []any{dep}
	}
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

func slicePin(sub domain.Submission, v domain.ArtifactVersion) domain.DependencyPin {
	return domain.DependencyPin{ArtifactRef: domain.ArtifactRef{ArtifactID: v.ArtifactID, VersionID: v.ID}, SubmissionID: sub.ID, TaskRevision: sub.TaskRevision}
}

func sliceDependency(scope domain.Scope, task domain.Task, pin *domain.DependencyPin) map[string]any {
	dep := map[string]any{"dependency_task_id": task.ID, "ready_when": "submitted"}
	if scope.ProjectID != "" {
		dep["source_project_id"] = scope.ProjectID
	}
	if scope.ChannelID != "" {
		dep["source_channel_id"] = scope.ChannelID
	}
	if pin != nil {
		dep["pin"] = pin
	}
	return dep
}

func sliceGrant(source domain.Scope, _ domain.Task, member domain.Member, v domain.ArtifactVersion) map[string]any {
	in := map[string]any{"recipient_member_id": member.ID, "artifact_id": v.ArtifactID, "version_id": v.ID}
	if source.ProjectID != "" {
		in["source_project_id"], in["source_channel_id"] = source.ProjectID, source.ChannelID
	}
	return in
}

func TestDependencyWithoutPinUsesStructuredReadiness(t *testing.T) {
	for _, tc := range []struct {
		condition domain.DependencyCondition
		artifact  bool
	}{
		{domain.DependencyAccepted, true},
		{domain.DependencyVerified, false},
		{domain.DependencySubmitted, false},
	} {
		t.Run(string(tc.condition), func(t *testing.T) {
			f := newFixture(t)
			h := sliceRoutes(t, f)
			upstream := sliceTask(t, h, f, "上游", nil)
			dep := sliceDependency(domain.Scope{}, upstream, nil)
			dep["ready_when"] = tc.condition
			downstream := sliceTask(t, h, f, "下游", dep)
			sliceAssign(t, f, downstream, f.member(t, "下游执行者", domain.Permanent), false)
			path := channelAPI(f.scope) + "/tasks/" + string(downstream.ID)
			checkAttempt := func(id string, status int) {
				sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, id, status, nil)
			}
			checkAttempt("before-submission", 409)
			f.message(t, domain.MessageInput{Content: "上游已经完成"}, key("chat completion"))
			checkAttempt("after-chat", 409)
			var versions []domain.ArtifactVersion
			if tc.artifact {
				versions = append(versions, slicePublish(t, h, f, upstream, "唯一成果正文", domain.ArtifactVersion{}))
			}
			sub := sliceSubmit(t, h, f, upstream, versions...)
			sourcePath := channelAPI(f.scope) + "/tasks/" + string(upstream.ID)
			if tc.condition != domain.DependencySubmitted {
				checkAttempt("after-submission", 409)
				sliceRequest(t, h, "POST", sourcePath+"/verifications", domain.VerificationInput{SubmissionID: sub.ID, Kind: "核对",
					Outcome: domain.VerificationPassed, Evidence: "核对交付记录"}, "verified", 201, nil)
			}
			if tc.condition == domain.DependencyAccepted {
				checkAttempt("after-verification", 409)
				sliceRequest(t, h, "POST", sourcePath+"/reviews", domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}, "accepted", 201, nil)
			}
			checkAttempt("ready", 201)
			var detail domain.TaskDetails
			sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
			if len(detail.Pins) != 1 {
				t.Fatal("dependency was not persisted")
			}
			pin := detail.Pins[0].Pin
			want := domain.DependencyPin{SubmissionID: sub.ID, TaskRevision: sub.TaskRevision}
			if tc.artifact {
				want = slicePin(sub, versions[0])
			}
			if pin == nil || *pin != want {
				t.Fatalf("dependency pin = %+v, want %+v", pin, want)
			}
		})
	}
}

func waitForSliceAttempt(t *testing.T, f fixture, task, attempt domain.ID) {
	t.Helper()
	waitFor(t, func() bool {
		page, err := f.s.Attempts(f.ctx, f.scope, task, domain.PageQuery{})
		return err == nil && len(page.Items) > 0 && page.Items[0].ID == attempt && page.Items[0].State == domain.RunSucceeded
	})
}

func confirmDeliveredDependencyInputs(f fixture) {
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		accepted := time.Now().UTC()
		receipt := domain.ExecutionReceipt{State: domain.RunFailed, Process: process, NativeSessionID: "native"}
		if err := events(domain.ProviderEvent{Process: &process, AcceptedAt: &accepted, NativeSessionID: receipt.NativeSessionID}); err != nil {
			return receipt, err
		}
		receipt.AcceptedAt = &accepted
		var prompt struct {
			WorkInputs []domain.TaskWorkInput `json:"work_inputs"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &prompt); err != nil {
			return receipt, err
		}
		if len(prompt.WorkInputs) > 0 {
			identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return receipt, err
			}
			for _, input := range prompt.WorkInputs {
				mutation := key("confirm dependency input " + string(input.ID))
				confirmed, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{
					Name: domain.ToolConfirmWorkInput,
					Input: domain.ToolConfirmWorkInputArgs{
						ToolWrite: domain.ToolWrite{IdempotencyKey: mutation.Key}, WorkInputID: input.ID,
					},
					PayloadSHA256: mutation.PayloadSHA256,
				})
				if err != nil {
					return receipt, err
				}
				if recorded, ok := confirmed.(domain.TaskWorkInput); !ok || recorded.ID != input.ID || recorded.Status != "consumed" {
					return receipt, fmt.Errorf("work input %s was not confirmed", input.ID)
				}
			}
		}
		finished := time.Now().UTC()
		receipt.State, receipt.FinishedAt = domain.RunSucceeded, &finished
		return receipt, nil
	}
}

func TestTextDependencyRequiresRebindAfterConstraintChange(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	upstream := sliceTask(t, h, f, "文字交付的上游", nil)
	old := sliceSubmit(t, h, f, upstream)
	oldPin := domain.DependencyPin{SubmissionID: old.ID, TaskRevision: old.TaskRevision}
	downstream := sliceTask(t, h, f, "使用文字交付的下游", sliceDependency(domain.Scope{}, upstream, nil))
	sliceAssign(t, f, downstream, f.member(t, "下游执行者", domain.Permanent), false)
	confirmDeliveredDependencyInputs(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	tasks := channelAPI(f.scope) + "/tasks/"
	path, sourcePath := tasks+string(downstream.ID), tasks+string(upstream.ID)
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start with original text", 201, &attempt)
	waitForSliceAttempt(t, f, downstream.ID, attempt.ID)
	var detail domain.TaskDetails
	sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
	if len(detail.Pins) != 1 || detail.Pins[0].Pin == nil || *detail.Pins[0].Pin != oldPin {
		t.Errorf("original text submission was not pinned: %+v", detail.Pins)
	}

	sliceRequest(t, h, "POST", sourcePath+"/work-inputs", domain.WorkInput{Content: "更新要求", Constraint: "需要新增明细"}, "change text source", 201, nil)
	var impacted domain.TaskDetails
	sliceRequest(t, h, "GET", path, nil, "", 200, &impacted)
	if len(impacted.Impacts) != 1 || impacted.Impacts[0].Kind != "stale_pinned_dependency" ||
		impacted.Impacts[0].SourceTaskID != upstream.ID || impacted.Impacts[0].RefID != old.ID || impacted.Impacts[0].NoticeMessageID == "" {
		t.Errorf("downstream text dependency impact missing: %+v", impacted.Impacts)
	}
	waitFor(t, func() bool {
		page, err := f.s.WorkInputs(f.ctx, f.scope, upstream.ID, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].Status == "consumed"
	})
	var updated domain.TaskDetails
	sliceRequest(t, h, "GET", sourcePath, nil, "", 200, &updated)
	waitForSliceAttempt(t, f, upstream.ID, updated.ActiveAttemptID)
	var fresh domain.Submission
	sliceRequest(t, h, "POST", sourcePath+"/submissions", domain.SubmissionInput{AttemptID: updated.ActiveAttemptID,
		Summary: "含新增明细的交付"}, "submit updated text", 201, &fresh)
	stale := domain.SubmissionInput{AttemptID: attempt.ID, Summary: "基于旧文字的交付"}
	sliceRequest(t, h, "POST", path+"/submissions", stale, "submit against invalidated text", 412, nil)
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "do not silently switch text submission", 409, nil)
	rebindPath := path + "/dependencies/" + string(upstream.ID) + "/rebind"
	sliceRequest(t, h, "POST", rebindPath, oldPin, "cannot rebind stale text", 409, nil)
	newPin := domain.DependencyPin{SubmissionID: fresh.ID, TaskRevision: fresh.TaskRevision}
	var rebound domain.Dependency
	sliceRequest(t, h, "POST", rebindPath, newPin, "explicit text rebind", 200, &rebound)
	if rebound.Pin == nil || *rebound.Pin != newPin || rebound.ReboundAt == nil || rebound.ReboundFromVersionID != "" {
		t.Fatalf("wrong text rebind receipt: %+v", rebound)
	}
	sliceRequest(t, h, "POST", path+"/submissions", stale, "submit old attempt after text rebind", 409, nil)
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start rebound text", 201, nil)
}

func TestRejectDownstreamAfterUpstreamRejection(t *testing.T) {
	for _, condition := range []domain.DependencyCondition{domain.DependencySubmitted, domain.DependencyVerified} {
		t.Run(string(condition), func(t *testing.T) {
			f := newFixture(t)
			h := sliceRoutes(t, f)
			channel := channelAPI(f.scope)
			sliceRequest(t, h, "PUT", channel+"/policy", domain.PolicyInput{Tier: domain.AuthorizedWrite, Enabled: true,
				AllowWorkspaceChanges: true}, "write policy", 200, nil)
			upstream := sliceTask(t, h, f, "上游待验收", nil)
			sourcePath := channel + "/tasks/" + string(upstream.ID)
			old := sliceSubmit(t, h, f, upstream)
			verifySource := func(sub domain.Submission) {
				if condition == domain.DependencyVerified {
					sliceRequest(t, h, "POST", sourcePath+"/verifications", domain.VerificationInput{SubmissionID: sub.ID,
						Kind: "复核", Outcome: domain.VerificationPassed, Evidence: "已核对对应交付"}, "verify-"+string(sub.ID), 201, nil)
				}
			}
			verifySource(old)
			pin := domain.DependencyPin{SubmissionID: old.ID, TaskRevision: old.TaskRevision}
			dependency := domain.DependencyInput{DependencyTaskID: upstream.ID, ReadyWhen: condition, Pin: &pin}
			accepted := sliceTask(t, h, f, "已接受旧版依赖", dependency)
			acceptedSub := sliceSubmit(t, h, f, accepted)
			acceptedPath := channel + "/tasks/" + string(accepted.ID)
			var previousReview domain.Review
			sliceRequest(t, h, "POST", acceptedPath+"/reviews", domain.ReviewInput{SubmissionID: acceptedSub.ID,
				Outcome: domain.ReviewAccepted}, "accept prior result", 201, &previousReview)

			var downstream domain.Task
			sliceRequest(t, h, "POST", channel+"/tasks", domain.TaskInput{Title: "下游写入任务", Acceptance: "核对上游交付",
				WorkspaceWrite: true, Dependencies: []domain.DependencyInput{dependency}}, "create downstream", 201, &downstream)
			worker := f.member(t, "下游执行者", domain.Permanent)
			var grant domain.WorkspaceGrant
			sliceRequest(t, h, "POST", channel+"/workspace-grants", domain.GrantInput{Root: t.TempDir(), MemberID: worker.ID,
				Scope: domain.ReadWrite}, "grant downstream write", 201, &grant)
			sliceAssign(t, f, downstream, worker, false, grant.ID)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			runAndSubmit := func(task domain.Task, summary string) domain.Submission {
				t.Helper()
				path := channel + "/tasks/" + string(task.ID)
				var attempt domain.Attempt
				sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "run "+summary, 201, &attempt)
				waitForSliceAttempt(t, f, task.ID, attempt.ID)
				var sub domain.Submission
				sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: summary}, "submit "+summary, 201, &sub)
				return sub
			}
			path := channel + "/tasks/" + string(downstream.ID)
			stale := runAndSubmit(downstream, "依赖旧上游的交付")
			sliceRequest(t, h, "POST", sourcePath+"/reviews", domain.ReviewInput{SubmissionID: old.ID, Outcome: domain.ReviewRejected,
				Reason: "原交付不符合范围"}, "reject upstream", 201, nil)
			sliceRequest(t, h, "POST", path+"/reviews", domain.ReviewInput{SubmissionID: stale.ID,
				Outcome: domain.ReviewAccepted}, "reject stale acceptance", 412, nil)
			reject := domain.ReviewInput{SubmissionID: stale.ID, Outcome: domain.ReviewRejected, Reason: "上游已拒收", Repair: true}
			sliceRequest(t, h, "POST", path+"/reviews", reject, "reject stale repair authority", 412, nil)
			var detail domain.TaskDetails
			sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
			if detail.Status != domain.TaskSubmitted || detail.CurrentSubmissionID != stale.ID || len(detail.Lineage) != 0 {
				t.Fatalf("failed acceptance or repair changed downstream: %+v", detail)
			}
			reject.Repair = false
			if condition == domain.DependencySubmitted {
				sliceRequest(t, h, "POST", path+"/reviews", reject, "reject downstream", 201, nil)
			} else {
				var pending domain.Page[domain.Decision]
				sliceRequest(t, h, "GET", "/api/v1/me/pending-decisions", nil, "", 200, &pending)
				if len(pending.Items) != 1 || pending.Items[0].Question.SubmissionID != stale.ID {
					t.Fatalf("downstream is missing from the review inbox: %+v", pending.Items)
				}
				decision := pending.Items[0]
				sliceRequest(t, h, "POST", "/api/v1/me/decisions/"+string(decision.ID)+"/answer",
					domain.AnswerInput{Version: decision.Version, Review: &reject}, "reject from inbox", 200, nil)
			}
			sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "before rebind", 409, nil)
			fresh := runAndSubmit(upstream, "同一任务版本的新上游交付")
			verifySource(fresh)
			rebindPath := path + "/dependencies/" + string(upstream.ID) + "/rebind"
			sliceRequest(t, h, "POST", rebindPath, pin, "old source still stale", 409, nil)
			freshPin := domain.DependencyPin{SubmissionID: fresh.ID, TaskRevision: fresh.TaskRevision}
			sliceRequest(t, h, "POST", rebindPath, freshPin, "bind fresh source", 200, nil)
			rerun := runAndSubmit(downstream, "依赖改绑后的交付")
			sliceRequest(t, h, "POST", path+"/reviews", domain.ReviewInput{SubmissionID: rerun.ID,
				Outcome: domain.ReviewAccepted}, "accept new downstream", 201, nil)
			var reviews domain.Page[domain.Review]
			sliceRequest(t, h, "GET", path+"/reviews", nil, "", 200, &reviews)
			if len(reviews.Items) != 2 || reviews.Items[0].SubmissionID != rerun.ID || reviews.Items[0].Outcome != domain.ReviewAccepted ||
				reviews.Items[1].SubmissionID != stale.ID || reviews.Items[1].Outcome != domain.ReviewRejected ||
				reviews.Items[1].Reason != reject.Reason || reviews.Items[1].RepairTaskID != "" {
				t.Fatalf("unexpected downstream review history: %+v", reviews.Items)
			}
			sliceRequest(t, h, "GET", acceptedPath, nil, "", 200, &detail)
			sliceRequest(t, h, "GET", acceptedPath+"/reviews", nil, "", 200, &reviews)
			if detail.Status != domain.TaskAccepted || detail.CurrentSubmissionID != acceptedSub.ID ||
				len(detail.Pins) != 1 || detail.Pins[0].Pin == nil || *detail.Pins[0].Pin != pin ||
				len(reviews.Items) != 1 || reviews.Items[0] != previousReview {
				t.Fatalf("upstream rejection changed an accepted result: %+v, %+v", detail, reviews.Items)
			}
		})
	}
}

func TestProviderReceivesExactTextDependency(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	channel := channelAPI(f.scope)
	upstream := sliceTask(t, h, f, "文本来源", nil)
	old := sliceSubmit(t, h, f, upstream)
	var privateTask domain.Task
	sliceRequest(t, h, "POST", channel+"/tasks", domain.TaskInput{Title: "无关任务来源", Acceptance: "验证文本"},
		"create private source", 201, &privateTask)
	privateAttempt := sliceAssign(t, f, privateTask, f.member(t, "无关任务执行者", domain.Permanent), true)
	privatePath := channel + "/tasks/" + string(privateTask.ID)
	var privateSub domain.Submission
	sliceRequest(t, h, "POST", privatePath+"/submissions", domain.SubmissionInput{AttemptID: privateAttempt.ID,
		Summary: "无关任务提交正文"}, "private submission", 201, &privateSub)
	var downstream domain.Task
	sliceRequest(t, h, "POST", channel+"/tasks", domain.TaskInput{Title: "核对上游任务固定提交", Acceptance: "使用指定文字交付",
		Dependencies: []domain.DependencyInput{
			{DependencyTaskID: upstream.ID, ReadyWhen: domain.DependencySubmitted},
		}}, "create text consumer", 201, &downstream)
	sliceAssign(t, f, downstream, f.member(t, "文本执行者", domain.Permanent), false)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	path := channel + "/tasks/" + string(downstream.ID)
	sourcePath := channel + "/tasks/" + string(upstream.ID)
	type textDependency struct {
		TaskID       domain.ID `json:"task_id"`
		SubmissionID domain.ID `json:"submission_id"`
		TaskRevision int64     `json:"task_revision"`
		Summary      string    `json:"summary"`
	}
	checkPrompt := func(sub domain.Submission) domain.RunRequest {
		t.Helper()
		var attempt domain.Attempt
		sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "use-"+string(sub.ID), 201, &attempt)
		req := nextRun(t, f.p)
		waitForSliceAttempt(t, f, downstream.ID, attempt.ID)
		var packet struct {
			ContextState struct {
				TextDependencies []textDependency `json:"text_dependencies"`
			} `json:"context_state"`
		}
		if err := json.Unmarshal([]byte(req.Prompt), &packet); err != nil {
			t.Fatal(err)
		}
		want := textDependency{TaskID: upstream.ID, SubmissionID: sub.ID, TaskRevision: sub.TaskRevision, Summary: sub.Summary}
		if got := packet.ContextState.TextDependencies; len(got) != 1 || got[0] != want {
			t.Errorf("provider text dependencies = %+v, want exactly %+v", got, want)
		}
		if strings.Contains(req.Prompt, privateSub.Summary) || strings.Contains(req.Prompt, string(privateSub.ID)) {
			t.Fatal("provider received a text submission from an unrelated task")
		}
		return req
	}
	first := checkPrompt(old)
	sliceRequest(t, h, "POST", sourcePath+"/reviews", domain.ReviewInput{SubmissionID: old.ID, Outcome: domain.ReviewRejected}, "return old text", 201, nil)
	var sourceAttempt domain.Attempt
	sliceRequest(t, h, "POST", sourcePath+"/attempts", domain.AttemptInput{}, "replace old text", 201, &sourceAttempt)
	nextRun(t, f.p)
	waitForSliceAttempt(t, f, upstream.ID, sourceAttempt.ID)
	var fresh domain.Submission
	sliceRequest(t, h, "POST", sourcePath+"/submissions", domain.SubmissionInput{AttemptID: sourceAttempt.ID, Summary: "新版文字报告"}, "new text", 201, &fresh)
	if fresh.TaskRevision != old.TaskRevision {
		t.Fatalf("rerun changed the task revision: %d, want %d", fresh.TaskRevision, old.TaskRevision)
	}
	sliceRequest(t, h, "POST", path+"/dependencies/"+string(upstream.ID)+"/rebind",
		domain.DependencyPin{SubmissionID: fresh.ID, TaskRevision: fresh.TaskRevision}, "switch text pin", 200, nil)
	rerun := checkPrompt(fresh)
	if rerun.NativeSessionID != "" || rerun.SessionID == first.SessionID {
		t.Fatalf("rebinding text did not create a fresh platform session: session %q, native %q", rerun.SessionID, rerun.NativeSessionID)
	}
	if strings.Contains(rerun.Prompt, string(old.ID)) || strings.Contains(rerun.Prompt, old.Summary) {
		t.Fatal("provider received stale dependency content after rebind")
	}
	sessions, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range sessions.Items {
		if session.ID == rerun.SessionID && session.TaskID == downstream.ID && session.Generation == 2 &&
			session.ResumedFromID == first.SessionID {
			return
		}
	}
	t.Fatal("rebound session has no durable task lane and predecessor binding")
}

func TestDependencyWithoutPinRequiresHumanChoiceForMultipleArtifacts(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	upstream := sliceTask(t, h, f, "上游", nil)
	first := slicePublish(t, h, f, upstream, "第一份输出", domain.ArtifactVersion{})
	second := slicePublish(t, h, f, upstream, "第二份输出", domain.ArtifactVersion{})
	sub := sliceSubmit(t, h, f, upstream, first, second)
	downstream := sliceTask(t, h, f, "下游", sliceDependency(domain.Scope{}, upstream, nil))
	sliceAssign(t, f, downstream, f.member(t, "下游执行者", domain.Permanent), false)
	path := channelAPI(f.scope) + "/tasks/" + string(downstream.ID)
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "ambiguous", 409, nil)
	pin := slicePin(sub, second)
	var selected domain.Dependency
	sliceRequest(t, h, "POST", path+"/dependencies/"+string(upstream.ID)+"/rebind", pin, "human-selects", 200, &selected)
	if selected.Pin == nil || *selected.Pin != pin || selected.ReboundAt == nil {
		t.Fatal("human choice was not recorded")
	}
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "after-choice", 201, nil)
}

func TestDependencyRebindPreservesRepairVersionAcrossArtifacts(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	upstream := sliceTask(t, h, f, "上游", nil)
	original := slicePublish(t, h, f, upstream, "拒收的成果", domain.ArtifactVersion{})
	sub := sliceSubmit(t, h, f, upstream, original)
	pin := slicePin(sub, original)
	dep := sliceDependency(domain.Scope{}, upstream, &pin)
	dep["ready_when"] = "accepted"
	downstream := sliceTask(t, h, f, "下游", dep)
	tasks := channelAPI(f.scope) + "/tasks/"
	var rejected domain.Review
	sliceRequest(t, h, "POST", tasks+string(upstream.ID)+"/reviews", domain.ReviewInput{SubmissionID: sub.ID,
		Outcome: domain.ReviewRejected, Reason: "请修正并单独提交", Repair: true}, "reject with repair", 201, &rejected)
	var repair domain.Task
	path := tasks + string(rejected.RepairTaskID)
	sliceRequest(t, h, "GET", path, nil, "", 200, &repair)
	replacement := slicePublish(t, h, f, repair, "修复任务的新成果", domain.ArtifactVersion{})
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "attempt repair", 201, &attempt)
	var submitted domain.Submission
	ref := domain.ArtifactRef{ArtifactID: replacement.ArtifactID, VersionID: replacement.ID}
	sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: "修复交付",
		Artifacts: []domain.ArtifactRef{ref}}, "submit repair", 201, &submitted)
	newPin := slicePin(submitted, replacement)
	rebindPath := tasks + string(downstream.ID) + "/dependencies/" + string(upstream.ID) + "/rebind"
	sliceRequest(t, h, "POST", rebindPath, newPin, "repair not accepted", 409, nil)
	sliceRequest(t, h, "POST", path+"/reviews", domain.ReviewInput{SubmissionID: submitted.ID, Outcome: domain.ReviewAccepted}, "accept repair", 201, nil)
	var rebound domain.Dependency
	sliceRequest(t, h, "POST", rebindPath, newPin, "rebind after acceptance", 200, &rebound)
	if rebound.Pin == nil || *rebound.Pin != newPin || rebound.DependencyTaskID != repair.ID ||
		rebound.ReboundFromVersionID != original.ID {
		t.Fatal("human rebind lost the original version or repaired submission")
	}
}

func TestCrossScopeDependencyAPI(t *testing.T) {
	for _, tc := range []struct {
		name            string
		separateProject bool
	}{{"other channel", false}, {"other project", true}} {
		t.Run(tc.name, func(t *testing.T) {
			recipient := newFixture(t)
			h := sliceRoutes(t, recipient)
			source := sliceChannel(t, recipient, tc.separateProject)
			upstream := sliceTask(t, h, source, "同名工作", nil)
			local := sliceTask(t, h, recipient, "同名工作", nil)
			first := slicePublish(t, h, source, upstream, "授权的旧版本", domain.ArtifactVersion{})
			sub := sliceSubmit(t, h, source, upstream, first)
			newer := slicePublish(t, h, source, upstream, "未提交的新版本", first)
			pin := slicePin(sub, first)
			downstream := sliceTask(t, h, recipient, "下游", sliceDependency(source.scope, upstream, &pin))
			dest := channelAPI(recipient.scope)
			sourcePath := channelAPI(source.scope)
			sliceRequest(t, h, "GET", dest+"/tasks/"+string(upstream.ID), nil, "", 404, nil)
			sliceRequest(t, h, "GET", sourcePath+"/tasks/"+string(downstream.ID), nil, "", 404, nil)
			sliceRequest(t, h, "GET", versionAPI(recipient.scope, first), nil, "", 404, nil)
			var detail struct {
				Pins []struct {
					domain.Dependency
					SourceProject domain.ID `json:"source_project_id"`
					SourceChannel domain.ID `json:"source_channel_id"`
				} `json:"pins"`
			}
			sliceRequest(t, h, "GET", dest+"/tasks/"+string(downstream.ID), nil, "", 200, &detail)
			if len(detail.Pins) != 1 || detail.Pins[0].DependencyTaskID != upstream.ID || detail.Pins[0].Pin == nil ||
				*detail.Pins[0].Pin != pin || detail.Pins[0].SourceProject != source.scope.ProjectID || detail.Pins[0].SourceChannel != source.scope.ChannelID {
				t.Fatal("dependency did not retain its exact upstream and scope")
			}
			badVersion := slicePin(sub, newer)
			badRevision := pin
			badRevision.TaskRevision++
			textPin := domain.DependencyPin{SubmissionID: sub.ID, TaskRevision: sub.TaskRevision}
			for _, check := range []struct {
				name   string
				dep    map[string]any
				status int
			}{
				{"no source scope", sliceDependency(domain.Scope{}, upstream, &pin), 404},
				{"only one source field", sliceDependency(domain.Scope{ChannelID: source.scope.ChannelID}, upstream, &pin), 400},
				{"wrong source scope", sliceDependency(source.scope, local, &pin), 404},
				{"no pin across scope", sliceDependency(source.scope, upstream, nil), 400},
				{"text pin across scope", sliceDependency(source.scope, upstream, &textPin), 400},
				{"version absent from submission", sliceDependency(source.scope, upstream, &badVersion), 412},
				{"wrong task revision", sliceDependency(source.scope, upstream, &badRevision), 412},
			} {
				t.Run(check.name, func(t *testing.T) {
					body := map[string]any{"title": "无效依赖", "acceptance": "核对", "dependencies": []any{check.dep}}
					sliceRequest(t, h, "POST", dest+"/tasks", body, check.name, check.status, nil)
				})
			}
			var tasks domain.Page[domain.Task]
			sliceRequest(t, h, "GET", dest+"/tasks", nil, "", 200, &tasks)
			if len(tasks.Items) != 2 {
				t.Fatal("invalid dependency created a partial downstream task")
			}
			rebind := dest + "/tasks/" + string(downstream.ID) + "/dependencies/" + string(upstream.ID) + "/rebind"
			sliceRequest(t, h, "POST", rebind, badVersion, "reject wrong rebind version", 412, nil)
			sliceRequest(t, h, "POST", rebind, textPin, "reject text rebind across scope", 400, nil)
			sliceRequest(t, h, "POST", sourcePath+"/tasks/"+string(downstream.ID)+"/dependencies/"+string(upstream.ID)+"/rebind", pin, "reject wrong rebind scope", 404, nil)
		})
	}
}

func TestConstraintChangeInvalidatesCrossScopeDependency(t *testing.T) {
	for _, tc := range []struct {
		name            string
		separateProject bool
	}{{"other channel", false}, {"other project", true}} {
		t.Run(tc.name, func(t *testing.T) {
			recipient := newFixture(t)
			h := sliceRoutes(t, recipient)
			source := sliceChannel(t, recipient, tc.separateProject)
			upstream := sliceTask(t, h, source, "来源内部任务", nil)
			version := slicePublish(t, h, source, upstream, "来源成果正文", domain.ArtifactVersion{})
			sub := sliceSubmit(t, h, source, upstream, version)
			pin := slicePin(sub, version)
			dep := sliceDependency(source.scope, upstream, &pin)
			downstream := sliceTask(t, h, recipient, "待执行的下游", dep)
			member := recipient.member(t, "下游执行者", domain.Permanent)
			sliceAssign(t, recipient, downstream, member, false)
			dest := channelAPI(recipient.scope)
			path := dest + "/tasks/" + string(downstream.ID)
			upstreamPath := channelAPI(source.scope) + "/tasks/" + string(upstream.ID)
			grantPath := dest + "/artifact-read-grants"
			sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "before grant", 403, nil)
			sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, downstream, member, version), "grant original", 201, nil)

			completed := sliceTask(t, h, recipient, "已接纳的下游", dep)
			completedSub := sliceSubmit(t, h, recipient, completed)
			completedPath := dest + "/tasks/" + string(completed.ID)
			sliceRequest(t, h, "POST", completedPath+"/reviews", domain.ReviewInput{SubmissionID: completedSub.ID,
				Outcome: domain.ReviewAccepted}, "accept downstream", 201, nil)

			input := domain.WorkInput{Content: "来源频道私有原文", Constraint: "来源频道私有约束"}
			var changed, replay domain.TaskWorkInput
			sliceRequest(t, h, "POST", upstreamPath+"/work-inputs", input, "change source constraint", 201, &changed)
			sliceRequest(t, h, "POST", upstreamPath+"/work-inputs", input, "change source constraint", 201, &replay)
			if changed.ID == "" || changed.ID != replay.ID || changed.TaskRevision != sub.TaskRevision+1 || changed.Status != "pending" {
				t.Fatalf("unexpected constraint change receipt: %+v, replay: %+v", changed, replay)
			}
			var current domain.TaskDetails
			sliceRequest(t, h, "GET", upstreamPath, nil, "", 200, &current)
			if current.Revision != changed.TaskRevision || current.Status != domain.TaskOpen || current.CurrentSubmissionID != "" ||
				len(current.Impacts) != 2 {
				t.Fatalf("upstream submission was not invalidated: %+v", current)
			}
			sliceRequest(t, h, "POST", upstreamPath+"/reviews", domain.ReviewInput{SubmissionID: sub.ID,
				Outcome: domain.ReviewAccepted}, "accept stale source", 412, nil)

			t.Run("impact receipt", func(t *testing.T) {
				var detail domain.TaskDetails
				body := sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
				if len(detail.Pins) != 1 || detail.Pins[0].Pin == nil || *detail.Pins[0].Pin != pin {
					t.Fatalf("constraint change rewrote the pin: %+v", detail.Pins)
				}
				if len(detail.Impacts) != 1 {
					t.Fatalf("downstream impact count = %d, want 1", len(detail.Impacts))
				}
				impact := detail.Impacts[0]
				if impact.Kind != "stale_pinned_dependency" || impact.TaskID != downstream.ID ||
					impact.TaskRevision != downstream.Revision || impact.SourceTaskID != upstream.ID || impact.RefID != version.ID ||
					impact.NoticeMessageID == "" {
					t.Fatalf("wrong downstream impact: %+v", impact)
				}
				var notice domain.Page[domain.Message]
				body += sliceRequest(t, h, "GET", dest+"/history?message_id="+string(impact.NoticeMessageID), nil, "", 200, &notice)
				if len(notice.Items) != 1 || notice.Items[0].Scope != recipient.scope || notice.Items[0].SourceKind != domain.SourcePlatform {
					t.Fatalf("notice was not recorded in the dependent channel: %+v", notice.Items)
				}
				for _, private := range []string{input.Content, input.Constraint, upstream.Title, "来源成果正文", string(changed.ID), string(changed.SourceMessageID)} {
					if strings.Contains(body, private) {
						t.Fatal("downstream receipt disclosed source channel content")
					}
				}
				var accepted domain.TaskDetails
				sliceRequest(t, h, "GET", completedPath, nil, "", 200, &accepted)
				if accepted.Status != domain.TaskAccepted || accepted.CurrentSubmissionID != completedSub.ID || len(accepted.Impacts) != 0 ||
					len(accepted.Pins) != 1 || accepted.Pins[0].Pin == nil || *accepted.Pins[0].Pin != pin {
					t.Fatalf("previously accepted work lost its provenance: %+v", accepted)
				}
			})
			t.Run("start with stale pin", func(t *testing.T) {
				sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start with stale pin", 409, nil)
				var attempts domain.Page[domain.Attempt]
				sliceRequest(t, h, "GET", path+"/attempts", nil, "", 200, &attempts)
				if len(attempts.Items) != 0 {
					t.Fatalf("rejected start created attempts: %+v", attempts.Items)
				}
			})
			t.Run("rebind to stale pin", func(t *testing.T) {
				rebind := path + "/dependencies/" + string(upstream.ID) + "/rebind"
				sliceRequest(t, h, "POST", rebind, pin, "rebind stale pin", 409, nil)
			})
			t.Run("rebind to new submission with explicit grant", func(t *testing.T) {
				confirmDeliveredDependencyInputs(source)
				if err := source.s.Start(source.ctx); err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool {
					page, err := source.s.WorkInputs(source.ctx, source.scope, upstream.ID, domain.PageQuery{})
					return err == nil && len(page.Items) == 1 && page.Items[0].Status == "consumed"
				})
				var updated domain.TaskDetails
				sliceRequest(t, h, "GET", upstreamPath, nil, "", 200, &updated)
				waitForSliceAttempt(t, source, upstream.ID, updated.ActiveAttemptID)
				replacement := slicePublish(t, h, source, updated.Task, "来源修改后的成果", version)
				var submitted domain.Submission
				ref := domain.ArtifactRef{ArtifactID: replacement.ArtifactID, VersionID: replacement.ID}
				sliceRequest(t, h, "POST", upstreamPath+"/submissions", domain.SubmissionInput{AttemptID: updated.ActiveAttemptID,
					Summary: "更新交付", Artifacts: []domain.ArtifactRef{ref}}, "submit new revision", 201, &submitted)
				newPin := slicePin(submitted, replacement)
				var rebound domain.Dependency
				rebind := path + "/dependencies/" + string(upstream.ID) + "/rebind"
				sliceRequest(t, h, "POST", rebind, newPin, "rebind current pin", 200, &rebound)
				if rebound.Pin == nil || *rebound.Pin != newPin || rebound.ReboundFromVersionID != version.ID {
					t.Fatalf("human rebind lost submission provenance: %+v", rebound)
				}
				sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "without new grant", 403, nil)
				sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, downstream, member, replacement), "grant new version", 201, nil)
				sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "start with current pin", 201, nil)
			})
		})
	}
}

func TestConstraintChangeWithdrawsCrossScopeDownstreamReview(t *testing.T) {
	recipient := newFixture(t)
	h := sliceRoutes(t, recipient)
	source := sliceChannel(t, recipient, false)
	upstream := sliceTask(t, h, source, "跨频道上游", nil)
	version := slicePublish(t, h, source, upstream, "原成果正文", domain.ArtifactVersion{})
	sub := sliceSubmit(t, h, source, upstream, version)
	pin := slicePin(sub, version)
	downstream := sliceTask(t, h, recipient, "等待终审的下游", sliceDependency(source.scope, upstream, &pin))
	member := recipient.member(t, "下游执行者", domain.Permanent)
	sliceAssign(t, recipient, downstream, member, false)
	dest := channelAPI(recipient.scope)
	path := dest + "/tasks/" + string(downstream.ID)
	sourcePath := channelAPI(source.scope) + "/tasks/" + string(upstream.ID)
	grantPath := dest + "/artifact-read-grants"
	sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, downstream, member, version), "grant for original review", 201, nil)
	confirmDeliveredDependencyInputs(source)
	if err := recipient.s.Start(recipient.ctx); err != nil {
		t.Fatal(err)
	}
	var attempt domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "run with original source", 201, &attempt)
	waitForSliceAttempt(t, recipient, downstream.ID, attempt.ID)
	var stale domain.Submission
	sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: "旧下游交付"}, "submit original result", 201, &stale)
	var originalCheck domain.Verification
	sliceRequest(t, h, "POST", path+"/verifications", domain.VerificationInput{SubmissionID: stale.ID,
		Kind: "核对", Outcome: domain.VerificationPassed, Evidence: "已核对原交付"}, "verify original result", 201, &originalCheck)
	inboxPath := "/api/v1/me/pending-decisions?project_id=" + string(recipient.scope.ProjectID) + "&channel_id=" + string(recipient.scope.ChannelID)
	var pending domain.Page[domain.Decision]
	sliceRequest(t, h, "GET", inboxPath, nil, "", 200, &pending)
	if len(pending.Items) != 1 || pending.Items[0].Question.SubmissionID != stale.ID {
		t.Fatalf("submission was not awaiting review: %+v", pending.Items)
	}
	oldDecision := pending.Items[0]

	sliceRequest(t, h, "POST", sourcePath+"/work-inputs", domain.WorkInput{Content: "约束调整", Constraint: "必须核对新版证据"}, "invalidate source in review", 201, nil)
	sliceRequest(t, h, "GET", inboxPath, nil, "", 200, &pending)
	if len(pending.Items) != 0 {
		t.Errorf("obsolete review remains pending: %+v", pending.Items)
	}
	accept := domain.ReviewInput{SubmissionID: stale.ID, Outcome: domain.ReviewAccepted}
	sliceRequest(t, h, "POST", path+"/reviews", accept, "accept stale downstream result", 412, nil)
	sliceRequest(t, h, "POST", "/api/v1/me/decisions/"+string(oldDecision.ID)+"/answer",
		domain.AnswerInput{Version: oldDecision.Version, Review: &accept}, "answer stale downstream review", 412, nil)
	var detail domain.TaskDetails
	sliceRequest(t, h, "GET", path, nil, "", 200, &detail)
	if detail.Status != domain.TaskOpen || detail.CurrentSubmissionID != "" ||
		len(detail.Impacts) != 1 || detail.Impacts[0].AffectedSubmissionID != stale.ID || len(detail.Pins) != 1 ||
		detail.Pins[0].Pin == nil || *detail.Pins[0].Pin != pin {
		t.Fatalf("stale submission did not leave a recoverable task and receipt: %+v", detail)
	}

	waitFor(t, func() bool {
		page, err := source.s.WorkInputs(source.ctx, source.scope, upstream.ID, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].Status == "consumed"
	})
	var updated domain.TaskDetails
	sliceRequest(t, h, "GET", sourcePath, nil, "", 200, &updated)
	waitForSliceAttempt(t, source, upstream.ID, updated.ActiveAttemptID)
	replacement := slicePublish(t, h, source, updated.Task, "满足新版约束的成果", version)
	ref := domain.ArtifactRef{ArtifactID: replacement.ArtifactID, VersionID: replacement.ID}
	var revisedSource domain.Submission
	sliceRequest(t, h, "POST", sourcePath+"/submissions", domain.SubmissionInput{AttemptID: updated.ActiveAttemptID, Summary: "新版上游交付",
		Artifacts: []domain.ArtifactRef{ref}}, "submit revised source", 201, &revisedSource)
	rebindPath := path + "/dependencies/" + string(upstream.ID) + "/rebind"
	sliceRequest(t, h, "POST", rebindPath, slicePin(revisedSource, replacement), "rebind stale downstream", 200, nil)
	sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: attempt.ID, Summary: "重用旧尝试"}, "old attempt after rebind", 409, nil)
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "rerun without revised grant", 403, nil)
	sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, downstream, member, replacement), "grant revised source", 201, nil)
	var rerun domain.Attempt
	sliceRequest(t, h, "POST", path+"/attempts", domain.AttemptInput{}, "rerun with revised source", 201, &rerun)
	waitForSliceAttempt(t, recipient, downstream.ID, rerun.ID)
	var fresh domain.Submission
	sliceRequest(t, h, "POST", path+"/submissions", domain.SubmissionInput{AttemptID: rerun.ID, Summary: "新版下游交付"}, "submit rerun", 201, &fresh)
	sliceRequest(t, h, "GET", inboxPath, nil, "", 200, &pending)
	if len(pending.Items) != 1 || pending.Items[0].ID == oldDecision.ID || pending.Items[0].Question.SubmissionID != fresh.ID {
		t.Fatalf("rerun did not create a fresh review: %+v", pending.Items)
	}
	accept.SubmissionID = fresh.ID
	sliceRequest(t, h, "POST", "/api/v1/me/decisions/"+string(pending.Items[0].ID)+"/answer",
		domain.AnswerInput{Version: pending.Items[0].Version, Review: &accept}, "accept rerun", 200, nil)
	var submissions domain.Page[domain.Submission]
	var checks domain.Page[domain.Verification]
	var reviews domain.Page[domain.Review]
	sliceRequest(t, h, "GET", path+"/submissions", nil, "", 200, &submissions)
	sliceRequest(t, h, "GET", path+"/verifications", nil, "", 200, &checks)
	sliceRequest(t, h, "GET", path+"/reviews", nil, "", 200, &reviews)
	if len(submissions.Items) != 2 || submissions.Items[0].ID != fresh.ID || submissions.Items[1].ID != stale.ID ||
		len(checks.Items) != 1 || checks.Items[0].ID != originalCheck.ID || checks.Items[0].SubmissionID != stale.ID ||
		len(reviews.Items) != 1 || reviews.Items[0].SubmissionID != fresh.ID || reviews.Items[0].Outcome != domain.ReviewAccepted {
		t.Fatalf("unexpected task history: submissions=%+v, verifications=%+v, reviews=%+v", submissions.Items, checks.Items, reviews.Items)
	}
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
			task := sliceTask(t, h, recipient, "接收方", nil)
			upstream := sliceTask(t, h, source, "来源", nil)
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

func TestDependencyPinDoesNotGrantMCPArtifactRead(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	source := sliceTask(t, h, f, "上游", nil)
	v := slicePublish(t, h, f, source, "仅分享此版本正文", domain.ArtifactVersion{})
	sub := sliceSubmit(t, h, f, source, v)
	pin := slicePin(sub, v)
	task := sliceTask(t, h, f, "下游", sliceDependency(domain.Scope{}, source, &pin))
	member := f.member(t, "接收成员", domain.Permanent)
	sliceAssign(t, f, task, member, false)
	sliceRequest(t, h, "POST", channelAPI(f.scope)+"/tasks/"+string(task.ID)+"/attempts", domain.AttemptInput{}, "schedule", 201, nil)
	ready := sliceHoldRun(f)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	token := sliceRunToken(t, ready)
	if got := sliceMCP(t, h, token, pin.ArtifactRef); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("dependency pin disclosed the artifact without a read grant")
	}
	var grant domain.ArtifactReadGrant
	path := channelAPI(f.scope) + "/artifact-read-grants"
	sliceRequest(t, h, "POST", path, sliceGrant(domain.Scope{}, task, member, v), "grant live", 201, &grant)
	in := domain.ToolReadArtifactInput{ArtifactRef: pin.ArtifactRef, ReadGrantID: grant.ID}
	if got := sliceMCP(t, h, token, in); !strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("active read grant did not resolve the exact artifact")
	}
	sliceRequest(t, h, "DELETE", path+"/"+string(grant.ID), nil, "revoke live", 200, nil)
	if got := sliceMCP(t, h, token, in); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("revoked grant still disclosed the artifact to a live execution")
	}
}

func TestRevokedCrossScopeGrantBlocksQueuedDependency(t *testing.T) {
	recipient := newFixture(t)
	h := sliceRoutes(t, recipient)
	source := sliceChannel(t, recipient, true)
	upstream := sliceTask(t, h, source, "上游", nil)
	v := slicePublish(t, h, source, upstream, "仅分享此版本正文", domain.ArtifactVersion{})
	unshared := slicePublish(t, h, source, upstream, "未授权版本正文", v)
	sub := sliceSubmit(t, h, source, upstream, v)
	pin := slicePin(sub, v)
	task := sliceTask(t, h, recipient, "下游", sliceDependency(source.scope, upstream, &pin))
	member := recipient.member(t, "接收成员", domain.Permanent)
	other := recipient.member(t, "其他成员", domain.Permanent)
	sliceAssign(t, recipient, task, member, false)
	dest := channelAPI(recipient.scope)
	attemptPath := dest + "/tasks/" + string(task.ID) + "/attempts"
	grantPath := dest + "/artifact-read-grants"
	sliceRequest(t, h, "POST", attemptPath, domain.AttemptInput{}, "without grant", 403, nil)
	sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, task, other, v), "other member grant", 201, nil)
	sliceRequest(t, h, "POST", grantPath, sliceGrant(source.scope, task, member, unshared), "other version grant", 201, nil)
	sliceRequest(t, h, "POST", attemptPath, domain.AttemptInput{}, "wrong grants", 403, nil)
	var granted domain.ArtifactReadGrant
	in := sliceGrant(source.scope, task, member, v)
	sliceRequest(t, h, "POST", grantPath, in, "first grant", 201, &granted)
	var queued domain.Attempt
	sliceRequest(t, h, "POST", attemptPath, domain.AttemptInput{}, "schedule while granted", 201, &queued)
	sliceRequest(t, h, "DELETE", grantPath+"/"+string(granted.ID), nil, "revoke before claim", 200, nil)
	recipient.message(t, domain.MessageInput{Content: "核对普通消息", RecipientMemberIDs: []domain.ID{other.ID}}, key("witness"))
	ready := sliceHoldRun(recipient)
	if err := recipient.s.Start(recipient.ctx); err != nil {
		t.Fatal(err)
	}
	witness := sliceRunToken(t, ready)
	identity, err := recipient.s.AuthenticateMember(recipient.ctx, witness)
	if err != nil || identity.TaskID != "" || identity.MemberID != other.ID {
		t.Fatal("the revoked dependency ran before the unrelated queued message")
	}
	if err := recipient.db.View(recipient.ctx, func(r domain.Reader) error {
		a, err := r.Attempt(recipient.scope.ProjectID, queued.ID)
		if err != nil {
			return err
		}
		if a.TurnID != "" || a.State != domain.RunStarting {
			return fmt.Errorf("revoked queued work acquired a turn")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var active domain.ArtifactReadGrant
	sliceRequest(t, h, "POST", grantPath, in, "new explicit grant", 201, &active)
	token := sliceRunToken(t, ready)
	identity, err = recipient.s.AuthenticateMember(recipient.ctx, token)
	if err != nil || identity.AttemptID != queued.ID || identity.MemberID != member.ID {
		t.Fatal("fresh grant did not unblock the original queued work")
	}
	args := map[string]any{"artifact_id": v.ArtifactID, "version_id": v.ID, "read_grant_id": active.ID}
	if got := sliceMCP(t, h, token, args); !strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("the bound recipient could not read the exact shared artifact")
	}
	if got := sliceMCP(t, h, witness, args); strings.Contains(got, "仅分享此版本正文") {
		t.Fatal("a different member used the grant")
	}
	args["project_id"] = source.scope.ProjectID
	if got := sliceMCP(t, h, token, args); !strings.Contains(got, "-32602") {
		t.Fatal("MCP accepted a source scope override")
	}
}
