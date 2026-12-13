package platform_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestConsoleDecisionReceiptShowsPersistedReviewOutcome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome domain.ReviewOutcome
	}{
		{"accepted", domain.ReviewAccepted},
		{"rejected", domain.ReviewRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, task, sub := submitTaskFixture(t, false)
			scope := f.scope
			scoped := scopedDecisionList(scope)
			api := libraryAPI(t, f)
			pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scoped, "", "", nil), http.StatusOK)
			if len(pending.Items) != 1 || pending.Items[0].Question.Action != domain.ReviewSubmission ||
				pending.Items[0].Question.SubmissionID != sub.ID {
				t.Fatalf("expected a decision for the submitted version, got %+v", pending.Items)
			}
			d := pending.Items[0]
			const note = "同一条验收意见"
			input := domain.AnswerInput{Version: d.Version, Review: &domain.ReviewInput{SubmissionID: sub.ID, Outcome: tc.outcome, Reason: note}}
			answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
			if tc.outcome == domain.ReviewRejected {
				legacy := map[string]any{"submission_id": sub.ID, "outcome": tc.outcome, "reason": note, "repair": true}
				reviewPath := channelAPI(scope) + "/tasks/" + string(task.ID) + "/reviews"
				sliceRequest(t, api.Handler, http.MethodPost, reviewPath, legacy, "legacy review", http.StatusBadRequest, nil)
				sliceRequest(t, api.Handler, http.MethodPost, answerPath, map[string]any{
					"version": d.Version, "review": legacy,
				}, "legacy answer", http.StatusBadRequest, nil)
			}
			type receipt struct {
				domain.Decision
				Review *struct {
					Outcome domain.ReviewOutcome `json:"outcome"`
					Reason  string               `json:"reason"`
				} `json:"answer_review"`
			}
			check := func(answer receipt) {
				t.Helper()
				if answer.ID != d.ID || answer.Status != domain.DecisionAnswered || answer.AnswerText != "提交终审决定" {
					t.Fatalf("unexpected answered decision: %+v", answer.Decision)
				}
				if answer.Review == nil || answer.Review.Outcome != tc.outcome || answer.Review.Reason != note {
					t.Errorf("review receipt = %+v, want %s with the user note", answer.Review, tc.outcome)
				}
			}
			answer := libraryResponse[receipt](t, libraryRequest(t, api, http.MethodPost, answerPath, "review", "", input), http.StatusOK)
			check(answer)
			replay := libraryResponse[receipt](t, libraryRequest(t, api, http.MethodPost, answerPath, "review", "", input), http.StatusOK)
			check(replay)
			if answer.AnswerID == "" || replay.AnswerID != answer.AnswerID || replay.AnswerMessageID != answer.AnswerMessageID {
				t.Fatal("重复作答未复用原回执")
			}
			api = reopenDecisionREST(t, f)
			receipts := libraryResponse[domain.Page[receipt]](t, libraryRequest(t, api, http.MethodGet, scoped+"&status=answered", "", "", nil), http.StatusOK)
			i := slices.IndexFunc(receipts.Items, func(r receipt) bool { return r.ID == d.ID })
			if i < 0 || receipts.Items[i].AnswerID != answer.AnswerID {
				t.Fatalf("answer lost after restart: %+v", receipts.Items)
			}
			check(receipts.Items[i])
			if receipts.Items[i].AnswerProgress != domain.AnswerSaved {
				t.Fatalf("单独记录意见不表示已续办，得到 %s", receipts.Items[i].AnswerProgress)
			}
			tasksPath := channelAPI(scope) + "/tasks"
			tasks := libraryResponse[domain.Page[domain.Task]](t, libraryRequest(t, api, http.MethodGet, tasksPath, "", "", nil), http.StatusOK)
			if len(tasks.Items) != 1 || tasks.Items[0].ID != task.ID {
				t.Fatalf("重复作答后任务发生变化，得到 %+v", tasks.Items)
			}
			reviewPath := tasksPath + "/" + string(task.ID) + "/reviews"
			reviews := libraryResponse[domain.Page[domain.Review]](t, libraryRequest(t, api, http.MethodGet, reviewPath, "", "", nil), http.StatusOK)
			if len(reviews.Items) != 1 || reviews.Items[0].ReviewInput != *input.Review {
				t.Fatalf("expected one review, got %+v", reviews.Items)
			}
		})
	}
}

func scopedDecisionList(scope domain.Scope) string {
	return "/api/v1/me/pending-decisions?project_id=" + string(scope.ProjectID) + "&channel_id=" + string(scope.ChannelID)
}

func reopenDecisionREST(t *testing.T, f fixture) *http.Server {
	t.Helper()
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := platform.New(f.serviceConfig, db, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f.s = s
	return libraryAPI(t, f)
}
