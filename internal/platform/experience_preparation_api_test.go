package platform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/provider"
)

func TestProjectExperienceRequiresHumanEvidence(t *testing.T) {
	f, owner, fixtureListener := newExperiencePreparationFixture(t, domain.ToolRecordExperience, domain.ToolSearchExperiences,
		domain.ToolSubmitResult, domain.ToolProposeTaskDecision)
	api := libraryAPI(t, f)
	origin, approval, task := approvePreparationParent(t, f, api)
	if approval.Question.RequestedTask == nil || approval.Question.RequestedTask.Title != "目标：核对旧版 CSV 导出" {
		t.Fatalf("expected work approval for the CSV investigation, got %+v", approval.Question.RequestedTask)
	}
	turn := fixtureListener.next(t)
	turn.finish(t)
	waitProviderRun(t, f, owner.ID, domain.RunSucceeded)

	channel := channelAPI(f.scope)
	taskPath := channel + "/tasks/" + string(task.ID)
	postSource := func(key, text string, reply domain.ID) domain.Message {
		t.Helper()
		return libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", key, "",
			domain.MessageInput{Content: text, ReplyToMessageID: reply, RecipientMemberIDs: []domain.ID{"unavailable-fixture-recipient"}}), http.StatusCreated).Message
	}
	negated := postSource("negated", "确认：不保留旧版导出器。", origin.ID)
	retracted := postSource("retracted", "撤回确认：保留旧版导出器。", origin.ID)
	otherSource := postSource("other-source", "另查新版导出器的列顺序。", origin.ID)
	quoted := postSource("quoted", "同事说过“确认保留旧版导出器”。", origin.ID)
	historical := postSource("historical", "上个月确认保留旧版导出器。", origin.ID)
	question := postSource("question", "确认保留旧版导出器？", origin.ID)
	confirmation := postSource("confirm", "确认保留旧版导出器。", origin.ID)
	libraryResponse[domain.Attempt](t, libraryRequest(t, api, http.MethodPost, taskPath+"/attempts", "retry-attempt", "",
		domain.AttemptInput{}), http.StatusCreated)
	turn = fixtureListener.next(t)
	history := libraryResponse[domain.Page[domain.Message]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/history", "", "", nil), http.StatusOK)
	idx := slices.IndexFunc(history.Items, func(m domain.Message) bool { return strings.HasPrefix(m.Content, "开始执行任务：") })
	if idx < 0 || history.Items[idx].SenderID != domain.LocalUser || history.Items[idx].SourceKind != domain.SourcePolicy {
		t.Fatal("starting the attempt did not produce the platform's user-labeled start notice")
	}
	notice := history.Items[idx]
	if idx := slices.IndexFunc(history.Items, func(m domain.Message) bool {
		return m.ID == approval.AnswerMessageID && m.SourceKind == domain.SourcePolicy
	}); idx < 0 {
		t.Fatal("the user's approval did not produce its canonical policy message")
	}

	path := experiencePath(f)
	if got := libraryRequest(t, api, http.MethodPost, path, "notice", "", experienceInput(origin, notice, "启动通知")); got.Code != http.StatusForbidden {
		t.Errorf("REST start notice returned HTTP %d, want HTTP 403", got.Code)
	}
	manual := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, path, "manual", "",
		experienceInput(origin, confirmation, "用户收录")), http.StatusCreated)
	if manual.ConfirmationMessageID != confirmation.ID || manual.ConfirmedAt.IsZero() || manual.Decision != "保留旧版导出方式" {
		t.Fatalf("local-user save lost its manually selected conclusion or source: %+v", manual)
	}

	args := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "chat"}, Problem: "CSV 兼容", Decision: "保留旧版导出器",
		Component: "csv", ApplicableVersion: "v2", OriginalMessageID: origin.ID, ConfirmationMessageID: confirmation.ID}
	unconfirmed := args
	call := func(in domain.ToolRecordExperienceInput) libraryRPCResult {
		t.Helper()
		return libraryResponse[libraryRPCResult](t, turn.call(t, domain.ToolRecordExperience, in, false), http.StatusOK)
	}
	deny := func(in domain.ToolRecordExperienceInput, want domain.Code) {
		t.Helper()
		reply := call(in)
		if !reply.Result.IsError {
			saved := libraryToolPayload[domain.ProjectExperience](t, reply, false)
			t.Errorf("%s saved %q as confirmed=%t, want %s", in.IdempotencyKey, saved.Decision, !saved.ConfirmedAt.IsZero(), string(want))
			return
		}
		if got := libraryToolPayload[domain.Problem](t, reply, true); got.Code != want {
			t.Errorf("%s returned %s, want %s", in.IdempotencyKey, string(got.Code), string(want))
		} else {
			t.Logf("%s returned %s", in.IdempotencyKey, string(got.Code))
		}
	}
	untrustedEvidence := []struct {
		key                string
		id                 domain.ID
		workWant, chatWant domain.Code
	}{
		{"start-notice", notice.ID, domain.NotFound, domain.Forbidden},
		{"work-approval", approval.AnswerMessageID, domain.PreconditionFailed, domain.PreconditionFailed},
		{"negated-confirmation", negated.ID, domain.NotFound, domain.PreconditionFailed},
		{"retracted-confirmation", retracted.ID, domain.NotFound, domain.PreconditionFailed},
		{"quoted-confirmation", quoted.ID, domain.NotFound, domain.PreconditionFailed},
		{"historical-confirmation", historical.ID, domain.NotFound, domain.PreconditionFailed},
		{"matching-chat-confirmation", confirmation.ID, domain.NotFound, domain.PreconditionFailed},
	}
	for _, evidence := range untrustedEvidence {
		misbound := args
		misbound.IdempotencyKey, misbound.ConfirmationMessageID = evidence.key, evidence.id
		deny(misbound, evidence.workWant)
	}
	misbound := args
	misbound.IdempotencyKey, misbound.Decision = "different-conclusion", "切换到新版导出器"
	deny(misbound, domain.NotFound)
	misbound = args
	misbound.IdempotencyKey, misbound.OriginalMessageID = "chat-other-context", otherSource.ID
	deny(misbound, domain.NotFound)
	misbound = args
	misbound.IdempotencyKey, misbound.ConfirmationMessageID, misbound.Decision = "confirmation-question", question.ID, "保留旧版导出器？"
	deny(misbound, domain.NotFound)

	draft := args
	draft.IdempotencyKey, draft.ConfirmationMessageID = "propose-experience", ""
	pending := pendingExperienceConfirmation(t, turn.call(t, domain.ToolRecordExperience, draft, false), origin, draft)
	staleAnswer := libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(pending.ID), "stale-experience-answer", "",
		domain.AnswerInput{Version: pending.Version + 1, OptionIndex: new(int)})
	if staleAnswer.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale experience answer returned HTTP %d: %s", staleAnswer.Code, staleAnswer.Body.String())
	}
	textAnswer := libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(pending.ID), "text-experience-answer", "",
		domain.AnswerInput{Version: pending.Version, Text: confirmation.Content})
	if textAnswer.Code != http.StatusBadRequest {
		t.Fatalf("free-text experience answer returned HTTP %d: %s", textAnswer.Code, textAnswer.Body.String())
	}

	discard := draft
	discard.IdempotencyKey, discard.Decision = "propose-unwanted-experience", "改用新版导出器"
	discarded := pendingExperienceConfirmation(t, turn.call(t, domain.ToolRecordExperience, discard, false), origin, discard)
	if discarded.ID == pending.ID {
		t.Fatal("different conclusions shared one approval receipt")
	}
	dismissIndex := 1
	dismissed := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(discarded.ID),
		"dismiss-experience", "", domain.AnswerInput{Version: discarded.Version, OptionIndex: &dismissIndex}), http.StatusOK)
	if dismissed.Status != domain.DecisionAnswered || dismissed.AnswerOptionIndex == nil || *dismissed.AnswerOptionIndex != dismissIndex {
		t.Fatalf("dismissed experience did not record its decision: %+v", dismissed)
	}
	dismissedArgs := discard
	dismissedArgs.IdempotencyKey, dismissedArgs.ConfirmationMessageID = "record-dismissed-experience", dismissed.AnswerMessageID
	deny(dismissedArgs, domain.PreconditionFailed)

	before := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
	if len(before.Items) != 1 || before.Items[0].ID != manual.ID {
		t.Fatalf("pending or dismissed proposals became project experience: %+v", before.Items)
	}

	approve := domain.AnswerInput{Version: pending.Version, OptionIndex: new(int)}
	confirmed := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(pending.ID),
		"approve-experience", "", approve), http.StatusOK)
	confirmedReplay := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(pending.ID),
		"approve-experience", "", approve), http.StatusOK)
	if confirmed.Status != domain.DecisionAnswered || confirmed.AnsweredAt == nil || confirmed.AnswerMessageID == "" ||
		confirmedReplay.AnswerMessageID != confirmed.AnswerMessageID || confirmedReplay.AnswerID != confirmed.AnswerID {
		t.Fatalf("experience approval did not return one stable receipt: %+v, replay=%+v", confirmed, confirmedReplay)
	}
	storedAfterApproval := libraryResponse[domain.Page[domain.ProjectExperience]](t,
		libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
	if len(storedAfterApproval.Items) != 2 || !slices.ContainsFunc(storedAfterApproval.Items, func(item domain.ProjectExperience) bool {
		return item.ID == pending.ID && item.OriginalMessageID == origin.ID && item.ConfirmationMessageID == confirmed.AnswerMessageID &&
			item.Decision == args.Decision && item.ApplicableVersion == args.ApplicableVersion && item.ConfirmedAt.Equal(*confirmed.AnsweredAt)
	}) {
		t.Fatalf("approval did not immediately record exactly the confirmed experience: %+v", storedAfterApproval.Items)
	}

	args.IdempotencyKey, args.ConfirmationMessageID = "record-confirmed-experience", confirmed.AnswerMessageID
	misbound = args
	misbound.IdempotencyKey, misbound.ApplicableVersion = "confirmed-different-version", "v3"
	deny(misbound, domain.PreconditionFailed)
	misbound = args
	misbound.IdempotencyKey, misbound.OriginalMessageID = "confirmed-other-original", otherSource.ID
	deny(misbound, domain.NotFound)
	saved := libraryToolPayload[domain.ProjectExperience](t, call(args), false)
	if saved.ID != pending.ID || saved.ConfirmationMessageID != confirmed.AnswerMessageID || saved.OriginalMessageID != origin.ID ||
		saved.TaskID != task.ID || !saved.ConfirmedAt.Equal(*confirmed.AnsweredAt) || saved.Decision != args.Decision {
		t.Fatalf("member replay did not return the existing confirmed experience: %+v", saved)
	}
	taskExperiences := toolResponse[domain.Page[domain.ProjectExperience]](t,
		turn.call(t, domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{}, false))
	if len(taskExperiences.Items) != 1 || taskExperiences.Items[0].ID != saved.ID {
		t.Fatalf("work search must return the confirmed task evidence only: %+v", taskExperiences.Items)
	}

	sub := toolResponse[domain.Submission](t, turn.call(t, domain.ToolSubmitResult, domain.ToolSubmitInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "submit"}, Summary: "旧 CSV 文件兼容已有列顺序"}, false))
	turn.finish(t)
	var submitRun domain.AgentRun
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs.Items {
			if run.Attempt != nil && run.Attempt.ID == sub.AttemptID {
				submitRun = run
				break
			}
		}
		switch submitRun.State {
		case domain.RunFailed, domain.RunUnknown, domain.RunAborted:
			t.Fatalf("submitted work did not produce a terminal success: state=%s reason=%s", submitRun.State, submitRun.Reason)
		}
		if submitRun.State == domain.RunSucceeded {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if submitRun.State != domain.RunSucceeded {
		t.Fatalf("submitted work was not settled: state=%s reason=%s", submitRun.State, submitRun.Reason)
	}
	review := libraryResponse[domain.Review](t, libraryRequest(t, api, http.MethodPost, taskPath+"/reviews", "accept", "",
		domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}), http.StatusCreated)

	later := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channel+"/messages", "review-evidence", "",
		domain.MessageInput{Content: "整理已接纳交付里的经验", RecipientMemberIDs: []domain.ID{owner.ID}}), http.StatusCreated).Message
	if later.Scope != origin.Scope || !origin.CreatedAt.Before(review.CreatedAt) || !review.CreatedAt.Before(later.CreatedAt) {
		t.Fatalf("expected one channel with original discussion at %s, then the review at %s, then new discussion at %s",
			origin.CreatedAt.Format(time.RFC3339Nano), review.CreatedAt.Format(time.RFC3339Nano), later.CreatedAt.Format(time.RFC3339Nano))
	}
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.s.AdvanceMessageRouteForTest(f.ctx, f.scope, later.ID); err != nil {
		t.Fatal(err)
	}
	if page, err := f.s.History(f.ctx, f.scope, domain.HistoryQuery{MessageID: later.ID}); err != nil || len(page.Items) != 1 ||
		page.Items[0].Route == nil || page.Items[0].Route.Status != domain.MessageRouteResolved {
		t.Fatalf("accepted-result discussion was not routed: %+v, %v", page, err)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		runs, err := f.s.AgentRuns(context.Background(), f.scope, owner.ID, domain.PageQuery{Limit: 10})
		if err != nil {
			t.Logf("follow-up run readback: %v", err)
			return
		}
		for _, run := range runs.Items {
			var trigger domain.ID
			if run.Trigger != nil {
				trigger = run.Trigger.ID
			}
			t.Logf("execution %s task=%s trigger=%s state=%s reason=%s", run.ID, run.TaskID, trigger, run.State, run.Reason)
		}
	})
	turn = fixtureListener.next(t)
	for _, evidence := range untrustedEvidence {
		misbound := unconfirmed
		misbound.IdempotencyKey, misbound.ConfirmationMessageID = "chat-"+evidence.key, evidence.id
		deny(misbound, evidence.chatWant)
	}
	fromReview := args
	fromReview.IdempotencyKey, fromReview.ConfirmationMessageID = "unrelated-review-conclusion", ""
	fromReview.ReviewID, fromReview.SubmissionID, fromReview.TaskID = review.ID, sub.ID, task.ID
	deny(fromReview, domain.PreconditionFailed)
	fromReview.IdempotencyKey, fromReview.Decision = "accepted-review-conclusion", sub.Summary
	first := call(fromReview)
	accepted := libraryToolPayload[domain.ProjectExperience](t, first, false)
	if accepted.OriginalMessageID != origin.ID || accepted.ReviewID != review.ID || accepted.SubmissionID != sub.ID ||
		accepted.TaskID != task.ID || accepted.Decision != sub.Summary || !accepted.ConfirmedAt.Equal(review.CreatedAt) {
		t.Fatalf("member save lost the accepted submission or its exact conclusion: %+v", accepted)
	}
	replay := call(fromReview)
	libraryToolPayload[domain.ProjectExperience](t, replay, false)
	if replay.Result.Content[0].Text != first.Result.Content[0].Text {
		t.Error("same-key replay changed the accepted experience receipt")
	}
	staleReview := fromReview
	staleReview.IdempotencyKey, staleReview.OriginalMessageID = "review-before-discussion", later.ID
	deny(staleReview, domain.PreconditionFailed)
	deny(staleReview, domain.PreconditionFailed)

	input := experienceInput(later, domain.Message{}, "人工收录旧交付")
	input.ReviewID, input.SubmissionID, input.TaskID = review.ID, sub.ID, task.ID
	reviewed := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, api, http.MethodPost, path, "accepted-review", "", input), http.StatusCreated)
	if reviewed.OriginalMessageID != later.ID || reviewed.ReviewID != review.ID || reviewed.SubmissionID != sub.ID || reviewed.TaskID != task.ID ||
		reviewed.Decision != input.Decision || !reviewed.ConfirmedAt.Equal(reviewed.SelectedAt) || !review.CreatedAt.Before(reviewed.ConfirmedAt) {
		t.Fatalf("local-user save lost its newly confirmed conclusion or the old review reference: %+v", reviewed)
	}

	proposal := toolResponse[domain.Decision](t, turn.call(t, domain.ToolProposeTaskDecision, domain.ToolProposeDecisionInput{
		ToolWrite: domain.ToolWrite{IdempotencyKey: "propose-retention"}, Question: "旧版导出器需要保留到什么时候？",
		Options: []domain.DecisionOption{{Label: "月底前保留旧版导出器", Effect: "confirm_experience"}}}, false))
	answer := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(proposal.ID)+"/answer",
		"answer-retention", "", domain.AnswerInput{Version: proposal.Version, Text: "我确认：月底前保留旧版导出器。", OptionIndex: new(int)}), http.StatusOK)
	fromAnswer := args
	fromAnswer.IdempotencyKey, fromAnswer.Decision = "answer-other-context", "月底前保留旧版导出器"
	fromAnswer.ConfirmationMessageID = answer.AnswerMessageID
	deny(fromAnswer, domain.PreconditionFailed)
	fromAnswer.IdempotencyKey, fromAnswer.OriginalMessageID = "answer-same-context", proposal.SourceMessageID
	deny(fromAnswer, domain.PreconditionFailed)

	fromAnswer.IdempotencyKey, fromAnswer.ConfirmationMessageID = "propose-retention-experience", ""
	retentionOrigin := domain.Message{ID: proposal.SourceMessageID, Scope: proposal.Scope}
	retention := pendingExperienceConfirmation(t, turn.call(t, domain.ToolRecordExperience, fromAnswer, false), retentionOrigin, fromAnswer)
	retentionAnswer := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, experienceConfirmationAnswerPath(retention.ID),
		"approve-retention-experience", "", domain.AnswerInput{Version: retention.Version, OptionIndex: new(int)}), http.StatusOK)
	fromAnswer.IdempotencyKey, fromAnswer.ConfirmationMessageID = "record-retention-experience", retentionAnswer.AnswerMessageID
	answered := libraryToolPayload[domain.ProjectExperience](t, call(fromAnswer), false)
	if answered.ID != retention.ID || answered.OriginalMessageID != proposal.SourceMessageID || answered.ConfirmationMessageID != retentionAnswer.AnswerMessageID ||
		answered.Decision != fromAnswer.Decision || answered.ConfirmedAt.IsZero() {
		t.Fatalf("member replay lost the approved retention experience: %+v", answered)
	}
	turn.finish(t)

	turn = fixtureListener.next(t)
	want := []domain.ID{manual.ID, saved.ID, reviewed.ID, accepted.ID, answered.ID}
	slices.Sort(want)
	checkExperiences := func(label string, items []domain.ProjectExperience) {
		t.Helper()
		got := make([]domain.ID, 0, len(items))
		for _, item := range items {
			got = append(got, item.ID)
			if item.ID == accepted.ID && (item.OriginalMessageID != origin.ID || item.ReviewID != review.ID || item.SubmissionID != sub.ID ||
				item.TaskID != task.ID || item.Decision != sub.Summary || !item.ConfirmedAt.Equal(review.CreatedAt)) {
				t.Errorf("%s changed the accepted experience or its provenance: %+v", label, item)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s returned %d experiences, want only the five correctly confirmed records", label, len(got))
		} else {
			t.Logf("%s returned only the five correctly confirmed records", label)
		}
	}
	stored := libraryResponse[domain.Page[domain.ProjectExperience]](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
	checkExperiences("REST list", stored.Items)
	found := toolResponse[domain.Page[domain.ProjectExperience]](t, turn.call(t, domain.ToolSearchExperiences, domain.ToolSearchExperiencesInput{}, false))
	checkExperiences("MCP search", found.Items)
	var packet struct {
		ContextState struct {
			Experience []domain.ProjectExperience `json:"experience"`
		} `json:"context_state"`
	}
	if err := json.Unmarshal([]byte(turn.prompt), &packet); err != nil {
		t.Fatal(err)
	}
	checkExperiences("next ACP prompt", packet.ContextState.Experience)
	turn.finish(t)
}

func experienceConfirmationAnswerPath(id domain.ID) string {
	return "/api/v1/me/decisions/" + string(id) + "/answer"
}

func pendingExperienceConfirmation(t *testing.T, response *httptest.ResponseRecorder, origin domain.Message, candidate domain.ToolRecordExperienceInput) domain.Decision {
	t.Helper()
	pending := toolResponse[struct {
		ID                  domain.ID        `json:"id"`
		PendingConfirmation *domain.Decision `json:"pending_confirmation"`
	}](t, response)
	d := pending.PendingConfirmation
	if pending.ID != "" || d == nil || d.ID == "" || d.Status != domain.DecisionOpen || d.Scope != origin.Scope ||
		d.SourceMessageID != origin.ID || d.Question.Action != domain.ConfirmExperience || d.AuthorMemberID != domain.Platform {
		t.Fatalf("expected a server-issued experience decision for the original message, got %+v", d)
	}
	if d.Question.Facts != "" {
		t.Fatal("member receipt disclosed server-read source text")
	}
	proof := d.Question.Experience
	if len(d.Question.Options) != 2 || d.Question.Options[0].Effect != string(domain.ConfirmExperience) || d.Question.Options[1].Effect != "dismiss" ||
		proof == nil || proof.Candidate.OriginalMessageID != origin.ID || proof.Candidate.Problem != candidate.Problem ||
		proof.Candidate.Decision != candidate.Decision || proof.Candidate.Component != candidate.Component ||
		proof.Candidate.ApplicableVersion != candidate.ApplicableVersion || proof.Candidate.Conditions != candidate.Conditions {
		t.Fatalf("confirmation didn't offer both choices for the displayed conclusion and version: %+v", d.Question)
	}
	return *d
}

func TestPreparationSplitReplaysAfterParentRevision(t *testing.T) {
	f, owner, fixtureListener := newExperiencePreparationFixture(t, domain.ToolCreateTask, domain.ToolSendMessage, domain.ToolSubmitResult)
	api := libraryAPI(t, f)
	_, _, parent := approvePreparationParent(t, f, api)
	turn := fixtureListener.next(t)
	args := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "split"}, Title: "核对准备事项", Acceptance: "列出核对结果"}
	first := turn.call(t, domain.ToolCreateTask, args, false)
	child := toolResponse[domain.Task](t, first)
	channel := channelAPI(f.scope)
	parentPath := channel + "/tasks/" + string(parent.ID)
	childPath := channel + "/tasks/" + string(child.ID)
	detail := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, childPath, "", "", nil), http.StatusOK)
	if detail.Mandate == nil || detail.Mandate.ParentTaskID != parent.ID || detail.Mandate.ParentMandateID == "" ||
		child.ChannelID != parent.ChannelID || child.WorkspaceWrite {
		t.Fatalf("preparation split has incorrect authority: %+v", detail)
	}
	message := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "message"}, Content: "已列出准备事项"}
	sent := turn.call(t, domain.ToolSendMessage, message, false)
	toolResponse[domain.MessageResult](t, sent)
	updated := libraryResponse[domain.TaskWorkInput](t, libraryRequest(t, api, http.MethodPost, parentPath+"/work-inputs", "new-constraint", "",
		domain.WorkInput{Content: "只使用当日样本", Constraint: "只使用当日样本"}), http.StatusCreated)
	if updated.TaskRevision != parent.Revision+1 {
		t.Fatalf("parent task work input advanced to revision %d, want %d", updated.TaskRevision, parent.Revision+1)
	}
	replay := turn.call(t, domain.ToolCreateTask, args, false)
	if replay.Code != first.Code || !bytes.Equal(replay.Body.Bytes(), first.Body.Bytes()) {
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, replay, http.StatusOK), true)
		t.Errorf("split replay after parent revision returned %s, want the original receipt", string(got.Code))
	} else {
		t.Log("split replay after parent revision returned the original MCP response byte for byte")
	}
	denied := func(label string, reply *httptest.ResponseRecorder, want domain.Code) {
		t.Helper()
		got := libraryToolPayload[domain.Problem](t, libraryResponse[libraryRPCResult](t, reply, http.StatusOK), true)
		if got.Code != want {
			t.Errorf("%s returned %s, want %s", label, string(got.Code), string(want))
		}
	}
	changed := args
	changed.Title = "不同的准备事项"
	denied("changed split payload", turn.call(t, domain.ToolCreateTask, changed, false), domain.Conflict)
	changed.IdempotencyKey = "new-split"
	denied("new split from the stale turn", turn.call(t, domain.ToolCreateTask, changed, false), domain.PreconditionFailed)
	if got := turn.call(t, domain.ToolSendMessage, message, false); got.Code != sent.Code || !bytes.Equal(got.Body.Bytes(), sent.Body.Bytes()) {
		t.Errorf("send_message replay after parent revision = HTTP %d %s, want the original response", got.Code, got.Body)
	}
	message.IdempotencyKey = "new-message"
	denied("new send_message from the stale turn", turn.call(t, domain.ToolSendMessage, message, false), domain.PreconditionFailed)
	if got := turn.call(t, domain.ToolCreateTask, args, true); got.Code != http.StatusUnauthorized {
		t.Errorf("split replay with an invalid bearer returned HTTP %d, want HTTP 401", got.Code)
	}
	revoked := owner.MemberInput
	revoked.Tools = []domain.ToolName{domain.ToolSendMessage}
	libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodPatch, channel+"/members/"+string(owner.ID), "revoke", "", revoked), http.StatusOK)
	denied("split replay with the tool revoked", turn.call(t, domain.ToolCreateTask, args, false), domain.Forbidden)
	persisted := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet,
		channel+"/tasks", "", "", nil), http.StatusOK)
	if len(persisted.Items) != 2 || !slices.ContainsFunc(persisted.Items, func(task domain.Task) bool { return task.ID == child.ID }) {
		t.Error("task list did not preserve exactly one committed child")
	}
	turn.finish(t)
}

func approvePreparationParent(t *testing.T, f fixture, api *http.Server) (domain.Message, domain.Decision, domain.Task) {
	t.Helper()
	path := channelAPI(f.scope)
	libraryResponse[domain.Policy](t, libraryRequest(t, api, http.MethodPut, path+"/policy", "preparation", "", domain.PolicyInput{
		Tier: domain.ReadOnlyCollab, Enabled: true, AllowPreparation: true, MaxAdmissions: 2}), http.StatusOK)
	const goal = "目标：核对旧版 CSV 导出"
	spec := fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: goal}
	fixtureRoutes.Store(goal, spec)
	defer fixtureRoutes.Delete(goal)
	work := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, path+"/messages", "start", "",
		domain.MessageInput{Content: goal}), http.StatusCreated)
	origin := work.Message
	if err := f.s.AdvanceMessageRouteForTest(context.WithValue(f.ctx, fixtureRouteKey{}, spec), f.scope, origin.ID); err != nil {
		t.Fatal(err)
	}
	decisions := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scopedDecisionList(f.scope), "", "", nil), http.StatusOK)
	pos := slices.IndexFunc(decisions.Items, func(d domain.Decision) bool {
		return d.SourceMessageID == origin.ID && d.Question.Action == domain.AuthorizeWork
	})
	if pos < 0 {
		t.Fatalf("chat did not ask the user to authorize the task: %+v", decisions)
	}
	pending := decisions.Items[pos]
	choice := 0
	answer := libraryResponse[domain.Decision](t, libraryRequest(t, api, http.MethodPost, "/api/v1/me/decisions/"+string(pending.ID)+"/answer",
		"authorize", "", domain.AnswerInput{Version: pending.Version, OptionIndex: &choice}), http.StatusOK)
	tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, path+"/tasks",
		"", "", nil), http.StatusOK)
	if answer.AnswerMessageID == "" || len(tasks.Items) != 1 {
		t.Fatal("user approval did not create its task and answer receipt")
	}
	return origin, answer, tasks.Items[0]
}

const experiencePreparationGate = "AW_EXPERIENCE_PREPARATION_GATE"

type experienceFixtureCall struct {
	Payload    json.RawMessage `json:"payload,omitempty"`
	WrongToken bool
}

type experienceFixtureReply struct {
	Status int
	Body   string
}

type experienceFixtureListener struct{ *net.TCPListener }

type experienceFixtureTools struct {
	in     *json.Decoder
	out    *json.Encoder
	prompt string
}

func newExperiencePreparationFixture(t *testing.T, names ...domain.ToolName) (fixture, domain.Member, experienceFixtureListener) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	d := genericEvidenceDescriptor(t, root, "experience-preparation", provider.TransportACP)
	d.Args = []string{"-test.run=^TestExperiencePreparationFixtureProcess$"}
	d.Env = append(d.Env, experiencePreparationGate+"="+listener.Addr().String())
	d.NoAccount = true
	d.Timeout = 20 * time.Second
	s, _ := prepareGenericEvidenceService(t, root, newGenericEvidenceRegistry(t, genericEvidenceBase{}, d))
	f, owner := genericEvidenceMember(t, s, d.ID)
	member := owner.MemberInput
	member.Tools = names
	api := libraryAPI(t, f)
	owner = libraryResponse[domain.Member](t, libraryRequest(t, api, http.MethodPatch, channelAPI(f.scope)+"/members/"+string(owner.ID),
		"grant-tools", "", member), http.StatusOK)
	f.startLegacyChannel(t)
	return f, owner, experienceFixtureListener{listener}
}

func (listener experienceFixtureListener) next(t *testing.T) experienceFixtureTools {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("offline ACP fixture did not reach session/prompt: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	turn := experienceFixtureTools{in: json.NewDecoder(conn), out: json.NewEncoder(conn)}
	if err := turn.in.Decode(&turn.prompt); err != nil {
		t.Fatal(err)
	}
	return turn
}

func (f experienceFixtureTools) finish(t *testing.T) {
	t.Helper()
	if err := f.out.Encode(experienceFixtureCall{}); err != nil {
		t.Fatal(err)
	}
}

func (f experienceFixtureTools) call(t *testing.T, name domain.ToolName, args any, wrongToken bool) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.out.Encode(experienceFixtureCall{Payload: payload, WrongToken: wrongToken}); err != nil {
		t.Fatal(err)
	}
	var reply experienceFixtureReply
	if err := f.in.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	response.WriteHeader(reply.Status)
	response.Body.WriteString(reply.Body)
	return response
}

func TestExperiencePreparationFixtureProcess(t *testing.T) {
	gate := os.Getenv(experiencePreparationGate)
	if gate == "" {
		return
	}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var setup struct {
		MCPServers []struct {
			Name, URL string
			Headers   []struct{ Name, Value string }
		}
	}
	for _, method := range []string{"initialize", "session/new", "session/prompt"} {
		var req struct {
			ID     int
			Method string
			Params json.RawMessage
		}
		if err := input.Decode(&req); err != nil || req.Method != method || req.ID == 0 {
			t.Fatalf("ACP expected %s, got %s: %v", method, req.Method, err)
		}
		var result any
		switch method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"mcpCapabilities": map[string]bool{"http": true}}}
		case "session/new":
			if json.Unmarshal(req.Params, &setup) != nil || len(setup.MCPServers) != 1 || setup.MCPServers[0].Name != domain.MemberMCPName ||
				len(setup.MCPServers[0].Headers) != 1 || setup.MCPServers[0].Headers[0].Name != "Authorization" {
				t.Fatal("ACP did not receive the member MCP server")
			}
			result = map[string]string{"sessionId": "offline-experience-preparation"}
		case "session/prompt":
			var prompt struct {
				Prompt []struct{ Text string }
			}
			if err := json.Unmarshal(req.Params, &prompt); err != nil || len(prompt.Prompt) == 0 {
				t.Fatalf("ACP did not receive the prompt: %v", err)
			}
			server := setup.MCPServers[0]
			runExperiencePreparationCalls(t, gate, server.URL, server.Headers[0].Value, prompt.Prompt[len(prompt.Prompt)-1].Text)
			result = map[string]string{"stopReason": "end_turn"}
		}
		if err := output.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func runExperiencePreparationCalls(t *testing.T, gate, endpoint, auth, prompt string) {
	t.Helper()
	control, err := net.DialTimeout("tcp4", gate, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	in, out := json.NewDecoder(control), json.NewEncoder(control)
	if err := out.Encode(prompt); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for {
		var call experienceFixtureCall
		if err := in.Decode(&call); err != nil {
			t.Fatal(err)
		}
		if len(call.Payload) == 0 {
			return
		}
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(call.Payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", auth)
		if call.WrongToken {
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", domain.MemberMCPVersion)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := out.Encode(experienceFixtureReply{Status: resp.StatusCode, Body: string(body)}); err != nil {
			t.Fatal(err)
		}
	}
}
