package platform_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProjectExperienceUsesSubmissionTurnTopic(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	source, sourceConfirmation := experienceMessages(t, f)
	target := f.message(t, domain.MessageInput{Content: "新话题：整理导出验收", Routing: domain.RoutePublic}, key("target")).Message
	targetConfirmation := f.message(t, domain.MessageInput{Content: "确认：保留旧版导出方式", ThreadID: target.ThreadID,
		Routing: domain.RoutePublic}, key("target confirmation")).Message
	artifact, err := f.s.PublishArtifact(f.ctx, source.Scope, domain.PublishInput{Name: "导出报告", Content: &source.Content}, key("report"))
	if err != nil {
		t.Fatal(err)
	}
	pin := domain.ArtifactRef{ArtifactID: artifact.ArtifactID, VersionID: artifact.ID}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "复盘成员", Role: "复盘", ProviderID: "test",
		Lifecycle: domain.Permanent, Tools: []domain.ToolName{domain.ToolRecordExperience}}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	defer close(release)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	discussion := func(scope domain.Scope) (domain.Message, domain.ExecutionIdentity, string) {
		t.Helper()
		message := f.message(t, domain.MessageInput{Content: "这里是复盘记录。", ThreadID: scope.ThreadID,
			Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{member.ID}}, key("discussion "+string(scope.ThreadID))).Message
		req := nextRun(t, f.p)
		var identity domain.ExecutionIdentity
		waitFor(t, func() bool {
			var err error
			identity, err = f.s.AuthenticateMember(f.ctx, req.MCPToken)
			return err == nil
		})
		if identity.Scope != scope || identity.TaskID != "" {
			t.Fatalf("discussion has scope %+v and task %q, want scope %+v and no task", identity.Scope, identity.TaskID, scope)
		}
		return message, identity, req.MCPToken
	}
	sourceRetirement, sourceTurn, _ := discussion(source.Scope)
	targetRetirement, targetTurn, targetToken := discussion(target.Scope)
	create := func(title string) domain.Task {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, source.Scope, domain.TaskInput{Title: title, Acceptance: "核对导出"}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	originTask := create("原话题执行的任务")
	linkedTask := create("关联话题执行的任务")
	seedReceipt := func(tx domain.Transaction, task domain.Task, turn domain.ExecutionIdentity, label string, at time.Time,
		outcome domain.ReviewOutcome, artifacts []domain.ArtifactRef) (domain.Submission, domain.Review, error) {
		attempt := domain.Attempt{ID: domain.ID(label + "-attempt"), ProjectID: task.ProjectID, ChannelID: task.ChannelID, TaskID: task.ID,
			TaskRevision: task.Revision, TurnID: turn.TurnID, ActorID: domain.LocalUser, State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}
		sub := domain.Submission{ID: domain.ID(label + "-submission"), TaskID: task.ID, TaskRevision: task.Revision, SubmittedBy: member.ID,
			SubmissionInput: domain.SubmissionInput{AttemptID: attempt.ID, Summary: label, Artifacts: artifacts}, CreatedAt: at}
		review := domain.Review{ID: domain.ID(label + "-review"), TaskID: task.ID, TaskRevision: task.Revision,
			ReviewInput: domain.ReviewInput{SubmissionID: sub.ID, Outcome: outcome}, ReviewedBy: domain.LocalUser, CreatedAt: at}
		if err := tx.SaveAttempt(attempt); err != nil {
			return sub, review, err
		}
		if err := tx.InsertSubmission(turn.Scope, sub); err != nil {
			return sub, review, err
		}
		return sub, review, tx.InsertReview(turn.Scope, review)
	}
	at := time.Now().UTC()
	var originSub, linkedSub, olderSub, foreignSub domain.Submission
	var originReview, linkedReview, olderReview, foreignReview domain.Review
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		for _, task := range []domain.Task{originTask, linkedTask} {
			if err := tx.LinkTask(target.Scope, task.ID, at); err != nil {
				return err
			}
		}
		var err error
		originSub, originReview, err = seedReceipt(tx, originTask, sourceTurn, "主话题附成果的接纳摘要", at, domain.ReviewAccepted, []domain.ArtifactRef{pin})
		if err != nil {
			return err
		}
		olderSub, olderReview, err = seedReceipt(tx, linkedTask, targetTurn, "关联话题早期提交摘要", at, domain.ReviewRejected, nil)
		if err != nil {
			return err
		}
		linkedSub, linkedReview, err = seedReceipt(tx, linkedTask, targetTurn, "关联话题纯文字接纳摘要", at.Add(time.Second), domain.ReviewAccepted, nil)
		if err != nil {
			return err
		}
		manual := domain.ExecutionIdentity{Scope: source.Scope}
		foreignSub, foreignReview, err = seedReceipt(tx, linkedTask, manual, "主话题的人工提交摘要", at.Add(2*time.Second), domain.ReviewRejected, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	channel := channelAPI(f.scope)
	threadQuery := "?thread_id=" + string(target.ThreadID)
	t.Run("read", func(t *testing.T) {
		tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, server, "GET", channel+"/tasks"+threadQuery, "", "", nil), 200)
		if !slices.ContainsFunc(tasks.Items, func(task domain.Task) bool { return task.ID == originTask.ID && task.ThreadID == source.ThreadID }) {
			t.Fatal("the target topic should still list the linked task with its original topic")
		}
		for _, tc := range []struct {
			resource               string
			accepted, old, foreign domain.ID
		}{
			{"submissions", linkedSub.ID, olderSub.ID, foreignSub.ID},
			{"reviews", linkedReview.ID, olderReview.ID, foreignReview.ID},
		} {
			t.Run(tc.resource, func(t *testing.T) {
				type receipt struct{ ID domain.ID }
				linkedPath := channel + "/tasks/" + string(linkedTask.ID) + "/" + tc.resource
				originPath := channel + "/tasks/" + string(originTask.ID) + "/" + tc.resource
				get := func(path string) domain.Page[receipt] {
					return libraryResponse[domain.Page[receipt]](t, libraryRequest(t, server, "GET", path, "", "", nil), 200)
				}
				if outside := get(originPath + threadQuery); len(outside.Items) != 0 || outside.NextCursor != "" {
					t.Errorf("linked task returned %d receipts from another topic", len(outside.Items))
				}
				wide := get(linkedPath + "?limit=1")
				if len(wide.Items) != 1 || wide.Items[0].ID != tc.foreign {
					t.Errorf("channel-wide read lost its latest receipt: %+v", wide)
				}
				manual := get(linkedPath + "?thread_id=" + string(source.ThreadID))
				if len(manual.Items) != 1 || manual.Items[0].ID != tc.foreign || manual.NextCursor != "" {
					t.Errorf("manual receipt with no turn should appear only in the origin topic: %+v", manual)
				}
				first := get(linkedPath + threadQuery + "&limit=1")
				if len(first.Items) != 1 || first.Items[0].ID != tc.accepted || first.NextCursor == "" {
					t.Fatalf("first topic page = %+v, want %s and a cursor", first, tc.accepted)
				}
				next := get(linkedPath + threadQuery + "&limit=1&before=" + first.NextCursor)
				if len(next.Items) != 1 || next.Items[0].ID != tc.old || next.NextCursor != "" {
					t.Fatalf("second topic page = %+v, want %s and no cursor", next, tc.old)
				}
				t.Log("topic read kept the current receipt and an older receipt on separate pages")
			})
		}
	})
	t.Run("save", func(t *testing.T) {
		input := experienceInput(target, domain.Message{}, "关联话题经验")
		input.TaskID, input.ReviewID, input.SubmissionID = originTask.ID, originReview.ID, originSub.ID
		if res := libraryRequest(t, server, "POST", path, "save-foreign", "", input); res.Code != http.StatusNotFound {
			t.Errorf("save with outside receipt returned HTTP %d, want 404", res.Code)
		}
		input.TaskID, input.ReviewID, input.SubmissionID = linkedTask.ID, linkedReview.ID, linkedSub.ID
		saved := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "save-local", "", input), 201)
		if saved.ThreadID != target.ThreadID || saved.SubmissionID != linkedSub.ID || saved.ReviewID != linkedReview.ID {
			t.Fatalf("save lost the current-topic plaintext receipt: %+v", saved)
		}
		t.Log("saved the plaintext receipt from the linked task's turn in this topic")
	})
	t.Run("retire", func(t *testing.T) {
		targetItem := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "target-experience", "",
			experienceInput(target, targetConfirmation, "待停用的关联话题经验")), 201)
		sourceItem := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "source-experience", "",
			experienceInput(source, sourceConfirmation, "待停用的主话题经验")), 201)
		input := domain.RetireExperienceInput{RetirementMessageID: targetRetirement.ID, ReplacementVersion: "v2",
			TaskID: originTask.ID, SubmissionID: originSub.ID, ReviewID: originReview.ID, Artifact: &pin}
		if res := libraryRequest(t, server, "POST", path+"/"+string(targetItem.ID)+"/retire", "retire-foreign", "", input); res.Code != http.StatusNotFound {
			t.Errorf("retire with outside receipt returned HTTP %d, want 404", res.Code)
		}
		input.RetirementMessageID = sourceRetirement.ID
		saved := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path+"/"+string(sourceItem.ID)+"/retire",
			"retire-local", "", input), 200)
		if saved.Retirement == nil || saved.Retirement.SubmissionID != originSub.ID || saved.Retirement.Artifact == nil || *saved.Retirement.Artifact != pin {
			t.Fatalf("retirement lost the current-topic receipt: %+v", saved.Retirement)
		}
		t.Log("retired the experience with the receipt and artifact in the receipt's own topic")
	})
	t.Run("member", func(t *testing.T) {
		call := func(input domain.ToolRecordExperienceInput) libraryRPCResult {
			t.Helper()
			return libraryResponse[libraryRPCResult](t, libraryRequest(t, server, "POST", domain.MemberMCPPath, "", targetToken, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": domain.ToolRecordExperience, "arguments": input},
			}), 200)
		}
		input := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "foreign-receipt"}, Problem: "经验复盘",
			Decision: originSub.Summary, Component: "csv", ApplicableVersion: "v1", OriginalMessageID: target.ID,
			TaskID: originTask.ID, ReviewID: originReview.ID, SubmissionID: originSub.ID}
		reply := call(input)
		if !reply.Result.IsError {
			t.Errorf("member recorded an experience from another topic's receipt")
		} else if problem := libraryToolPayload[domain.Problem](t, reply, true); problem.Code != domain.NotFound {
			t.Errorf("outside receipt returned %s, want %s", problem.Code, domain.NotFound)
		}
		input.IdempotencyKey, input.Decision = "local-receipt", linkedSub.Summary
		input.TaskID, input.ReviewID, input.SubmissionID = linkedTask.ID, linkedReview.ID, linkedSub.ID
		saved := libraryToolPayload[domain.ProjectExperience](t, call(input), false)
		if saved.Decision != linkedSub.Summary || saved.ThreadID != target.ThreadID || !saved.ConfirmedAt.Equal(linkedReview.CreatedAt) {
			t.Fatalf("member did not record the current-topic accepted conclusion: %+v", saved)
		}
		t.Log("member recorded the current-topic accepted plaintext conclusion")
	})
}

func TestProjectExperienceRequiresMessageInPhysicalAndCurrentTopic(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	origin, confirmation := experienceMessages(t, f)
	other := f.message(t, domain.MessageInput{Content: "新话题：另一期导出", Routing: domain.RoutePublic}, key("other topic")).Message
	move := func(message domain.Message, destination domain.ID) {
		t.Helper()
		if _, err := f.s.CorrectThread(f.ctx, f.scope, domain.ThreadCorrectionInput{MessageID: message.ID, ThreadID: destination},
			key("move "+string(message.ID)+"/"+string(destination))); err != nil {
			t.Fatal(err)
		}
	}
	move(other, origin.ThreadID)
	local := f.message(t, domain.MessageInput{Content: "决定：停用旧版导出。", ThreadID: origin.ThreadID,
		Routing: domain.RoutePublic}, key("local retirement")).Message
	expectProblem := func(t *testing.T, response *httptest.ResponseRecorder, status int, code domain.Code) {
		t.Helper()
		if response.Code != status {
			t.Errorf("HTTP %d, want %d: %s", response.Code, status, response.Body.String())
			return
		}
		problem := libraryResponse[struct{ Error domain.Problem }](t, response, status).Error
		if problem.Code != code || !strings.Contains(problem.Message, "请选择") || !strings.Contains(problem.Message, "当前话题") {
			t.Errorf("error = %+v, want %s and instructions to choose a source in the current topic", problem, code)
		}
	}
	t.Run("original", func(t *testing.T) {
		input := experienceInput(origin, local, "被移入的原始消息")
		input.OriginalMessageID = other.ID
		expectProblem(t, libraryRequest(t, server, "POST", path, "moved-original", "", input), 412, domain.PreconditionFailed)
	})
	t.Run("confirmation", func(t *testing.T) {
		expectProblem(t, libraryRequest(t, server, "POST", path, "moved-confirmation", "", experienceInput(origin, other, "被移入的确认消息")),
			412, domain.PreconditionFailed)
	})
	t.Run("retirement", func(t *testing.T) {
		item := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", path, "local-original", "",
			experienceInput(origin, confirmation, "使用本话题消息")), 201)
		retire := path + "/" + string(item.ID) + "/retire"
		expectProblem(t, libraryRequest(t, server, "POST", retire, "moved-retirement", "", domain.RetireExperienceInput{RetirementMessageID: other.ID}),
			412, domain.PreconditionFailed)
		retired := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, "POST", retire, "local-retirement", "",
			domain.RetireExperienceInput{RetirementMessageID: local.ID}), 200)
		if retired.Retirement == nil || retired.Retirement.RetirementMessageID != local.ID {
			t.Fatalf("retirement lost its current-topic message: %+v", retired.Retirement)
		}
		t.Log("saved and retired the experience with local messages")
	})
	t.Run("moved out", func(t *testing.T) {
		move(local, other.ThreadID)
		expectProblem(t, libraryRequest(t, server, "POST", path, "moved-out-confirmation", "", experienceInput(origin, local, "被移出的确认消息")),
			404, domain.NotFound)
	})
}
