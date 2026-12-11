package platform_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProjectExperienceUsesScopedSubmissionAndReview(t *testing.T) {
	f := newFixture(t)
	server, path := libraryAPI(t, f), experiencePath(f)
	foreign := f
	foreign.scope = f.fixtureChannel(t, "另一导出频道", "foreign channel")
	messages := func(f fixture, suffix string) (domain.Message, domain.Message) {
		original := storedVerificationSource(t, f, domain.MessageInput{Content: "核对旧版导出"}, key("source "+suffix))
		confirmation := storedVerificationSource(t, f, domain.MessageInput{Content: "确认保留旧版表头", ReplyToMessageID: original.ID}, key("confirm "+suffix))
		return original, confirmation
	}
	localOriginal, localConfirmation := messages(f, "local")
	foreignOriginal, foreignConfirmation := messages(foreign, "foreign")
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "复盘成员", Role: "复盘", ProviderID: "test", Lifecycle: domain.Permanent,
		Tools: []domain.ToolName{domain.ToolRecordExperience}}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{Name: "导出报告", Content: &localOriginal.Content}, key("report"))
	if err != nil {
		t.Fatal(err)
	}
	pin := domain.ArtifactRef{ArtifactID: artifact.ArtifactID, VersionID: artifact.ID}
	makeTask := func(scope domain.Scope, title string) domain.Task {
		t.Helper()
		task, err := f.s.CreateTask(f.ctx, scope, domain.TaskInput{Title: title, Acceptance: "核对导出"}, key(title))
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	localTask := makeTask(f.scope, "本频道的导出任务")
	foreignTask := makeTask(foreign.scope, "另一频道的导出任务")
	type receipt struct {
		sub    domain.Submission
		review domain.Review
	}
	seed := func(tx domain.Transaction, scope domain.Scope, task domain.Task, label string, at time.Time, outcome domain.ReviewOutcome, artifacts []domain.ArtifactRef) (receipt, error) {
		attempt := domain.Attempt{ID: domain.ID(label + "-attempt"), ProjectID: task.ProjectID, ChannelID: task.ChannelID, TaskID: task.ID,
			TaskRevision: task.Revision, ActorID: domain.LocalUser, State: domain.RunSucceeded, CreatedAt: at, UpdatedAt: at}
		sub := domain.Submission{ID: domain.ID(label + "-submission"), TaskID: task.ID, TaskRevision: task.Revision, SubmittedBy: domain.LocalUser,
			SubmissionInput: domain.SubmissionInput{AttemptID: attempt.ID, Summary: label, Artifacts: artifacts}, CreatedAt: at}
		review := domain.Review{ID: domain.ID(label + "-review"), TaskID: task.ID, TaskRevision: task.Revision,
			ReviewInput: domain.ReviewInput{SubmissionID: sub.ID, Outcome: outcome}, ReviewedBy: domain.LocalUser, CreatedAt: at}
		out := receipt{sub: sub, review: review}
		if err := tx.SaveAttempt(attempt); err != nil {
			return out, err
		}
		if err := tx.InsertSubmission(scope, sub); err != nil {
			return out, err
		}
		return out, tx.InsertReview(scope, review)
	}
	var old, current, outside receipt
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		at := time.Now().UTC()
		var err error
		old, err = seed(tx, f.scope, localTask, "旧版导出拒收", at, domain.ReviewRejected, nil)
		if err != nil {
			return err
		}
		current, err = seed(tx, f.scope, localTask, "导出成果已核对", at.Add(time.Second), domain.ReviewAccepted, []domain.ArtifactRef{pin})
		if err != nil {
			return err
		}
		outside, err = seed(tx, foreign.scope, foreignTask, "另一频道的已接纳成果", at.Add(2*time.Second), domain.ReviewAccepted, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, resource := range []struct {
		name          string
		first, second domain.ID
	}{
		{"submissions", current.sub.ID, old.sub.ID},
		{"reviews", current.review.ID, old.review.ID},
	} {
		t.Run(resource.name, func(t *testing.T) {
			type item struct{ ID domain.ID }
			base := channelAPI(f.scope) + "/tasks/" + string(localTask.ID) + "/" + resource.name
			first := libraryResponse[domain.Page[item]](t, libraryRequest(t, server, http.MethodGet, base+"?limit=1", "", "", nil), http.StatusOK)
			if len(first.Items) != 1 || first.Items[0].ID != resource.first || first.NextCursor == "" {
				t.Fatalf("first page %+v", first)
			}
			second := libraryResponse[domain.Page[item]](t, libraryRequest(t, server, http.MethodGet, base+"?limit=1&before="+first.NextCursor, "", "", nil), http.StatusOK)
			if len(second.Items) != 1 || second.Items[0].ID != resource.second || second.NextCursor != "" {
				t.Fatalf("second page %+v", second)
			}
			bad := channelAPI(foreign.scope) + "/tasks/" + string(localTask.ID) + "/" + resource.name
			foreignRead := libraryResponse[domain.Page[item]](t, libraryRequest(t, server, http.MethodGet, bad, "", "", nil), http.StatusOK)
			if len(foreignRead.Items) != 0 || foreignRead.NextCursor != "" {
				t.Fatalf("foreign task receipts %+v", foreignRead)
			}
		})
	}
	input := experienceInput(localOriginal, domain.Message{}, "本频道导出经验")
	input.TaskID, input.ReviewID, input.SubmissionID = localTask.ID, outside.review.ID, outside.sub.ID
	if reply := libraryRequest(t, server, http.MethodPost, path, "foreign-save", "", input); reply.Code != http.StatusNotFound {
		t.Fatalf("save using another channel's receipt HTTP %d: %s", reply.Code, reply.Body)
	}
	input.ReviewID, input.SubmissionID, input.Artifact = current.review.ID, current.sub.ID, &pin
	item := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, http.MethodPost, path, "local-save", "", input), http.StatusCreated)
	if item.ChannelID != f.scope.ChannelID || item.SubmissionID != current.sub.ID || item.ReviewID != current.review.ID || item.Artifact == nil || *item.Artifact != pin {
		t.Fatalf("saved experience lost the exact source receipt: %+v", item)
	}
	localRetirement := storedVerificationSource(t, f, domain.MessageInput{Content: "决定：停用旧版导出。", ReplyToMessageID: localOriginal.ID}, key("retirement"))
	retirePath := path + "/" + string(item.ID) + "/retire"
	retire := domain.RetireExperienceInput{RetirementMessageID: foreignConfirmation.ID, ReplacementVersion: "v2", TaskID: localTask.ID,
		SubmissionID: current.sub.ID, ReviewID: current.review.ID, Artifact: &pin}
	if reply := libraryRequest(t, server, http.MethodPost, retirePath, "foreign-retirement", "", retire); reply.Code != http.StatusNotFound {
		t.Fatalf("retire using another channel's source HTTP %d: %s", reply.Code, reply.Body)
	}
	retire.RetirementMessageID = localRetirement.ID
	saved := libraryResponse[domain.ProjectExperience](t, libraryRequest(t, server, http.MethodPost, retirePath, "local-retirement", "", retire), http.StatusOK)
	if saved.Retirement == nil || saved.Retirement.SubmissionID != current.sub.ID || saved.Retirement.Artifact == nil || *saved.Retirement.Artifact != pin {
		t.Fatalf("retirement lost the recorded receipt or version: %+v", saved.Retirement)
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
	f.message(t, domain.MessageInput{Content: "整理这次导出的经验", RecipientMemberIDs: []domain.ID{member.ID}}, key("discussion"))
	run := nextRun(t, f.p)
	waitFor(t, func() bool {
		id, err := f.s.AuthenticateMember(f.ctx, run.MCPToken)
		return err == nil && id.Scope == f.scope && id.TaskID == ""
	})
	call := func(in domain.ToolRecordExperienceInput) libraryRPCResult {
		t.Helper()
		return libraryResponse[libraryRPCResult](t, libraryRequest(t, server, http.MethodPost, domain.MemberMCPPath, "", run.MCPToken, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": domain.ToolRecordExperience, "arguments": in},
		}), http.StatusOK)
	}
	in := domain.ToolRecordExperienceInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "foreign-receipt"}, Problem: "复盘导出",
		Decision: current.sub.Summary, Component: "csv", ApplicableVersion: "v1", OriginalMessageID: localOriginal.ID, TaskID: localTask.ID,
		ReviewID: outside.review.ID, SubmissionID: outside.sub.ID}
	if problem := libraryToolPayload[domain.Problem](t, call(in), true); problem.Code != domain.NotFound {
		t.Fatalf("MCP outside receipt = %+v", problem)
	}
	in.IdempotencyKey, in.ReviewID, in.SubmissionID = "local-receipt", current.review.ID, current.sub.ID
	got := libraryToolPayload[domain.ProjectExperience](t, call(in), false)
	if got.ChannelID != f.scope.ChannelID || got.Decision != current.sub.Summary || !got.ConfirmedAt.Equal(current.review.CreatedAt) {
		t.Fatalf("MCP experience lost its exact accepted source: %+v", got)
	}

	t.Run("message authority", func(t *testing.T) {
		for _, entry := range []struct {
			id                     string
			original, confirmation domain.Message
		}{
			{"foreign-original", foreignOriginal, localConfirmation},
			{"foreign-confirmation", localOriginal, foreignConfirmation},
		} {
			input := experienceInput(localOriginal, localConfirmation, "跨频道来源")
			input.OriginalMessageID, input.ConfirmationMessageID = entry.original.ID, entry.confirmation.ID
			reply := libraryRequest(t, server, http.MethodPost, path, entry.id, "", input)
			problem := libraryResponse[struct{ Error domain.Problem }](t, reply, http.StatusNotFound).Error
			if problem.Code != domain.NotFound || !strings.Contains(problem.Message, "当前频道") {
				t.Fatalf("source error %+v", problem)
			}
		}
	})
}
