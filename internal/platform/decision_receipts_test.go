package platform_test

import (
	"errors"
	"net/http"
	"path/filepath"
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
		repair  bool
	}{
		{"accepted", domain.ReviewAccepted, false},
		{"rejected", domain.ReviewRejected, false},
		{"rejected and repaired", domain.ReviewRejected, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, task, sub := submitForVerification(t, false, false)
			scope := f.scope
			scope.ThreadID = task.ThreadID
			scoped := scopedDecisionList(scope)
			api := libraryAPI(t, f)
			pending := libraryResponse[domain.Page[domain.Decision]](t, libraryRequest(t, api, http.MethodGet, scoped, "", "", nil), http.StatusOK)
			if len(pending.Items) != 1 || pending.Items[0].Question.Action != domain.ReviewSubmission ||
				pending.Items[0].Question.SubmissionID != sub.ID {
				t.Fatalf("expected a decision for the submitted version, got %+v", pending.Items)
			}
			d := pending.Items[0]
			const note = "同一条验收意见"
			input := domain.AnswerInput{Version: d.Version, Review: &domain.ReviewInput{SubmissionID: sub.ID, Outcome: tc.outcome, Reason: note, Repair: tc.repair}}
			answerPath := "/api/v1/me/decisions/" + string(d.ID) + "/answer"
			type receipt struct {
				domain.Decision
				Review *struct {
					Outcome domain.ReviewOutcome `json:"outcome"`
					Reason  string               `json:"reason"`
					Repair  bool                 `json:"repair"`
				} `json:"answer_review"`
			}
			check := func(answer receipt) {
				t.Helper()
				if answer.ID != d.ID || answer.Status != domain.DecisionAnswered || answer.AnswerText != "提交终审决定" {
					t.Fatalf("unexpected answered decision: %+v", answer.Decision)
				}
				if answer.Review == nil || answer.Review.Outcome != tc.outcome || answer.Review.Reason != note || answer.Review.Repair != tc.repair {
					t.Errorf("review receipt = %+v, want %s with repair=%t and the user note", answer.Review, tc.outcome, tc.repair)
				}
			}
			answer := libraryResponse[receipt](t, libraryRequest(t, api, http.MethodPost, answerPath, "review", "", input), http.StatusOK)
			check(answer)
			api = reopenDecisionREST(t, f)
			receipts := libraryResponse[domain.Page[receipt]](t, libraryRequest(t, api, http.MethodGet, scoped+"&status=answered", "", "", nil), http.StatusOK)
			i := slices.IndexFunc(receipts.Items, func(r receipt) bool { return r.ID == d.ID })
			if i < 0 || receipts.Items[i].AnswerID != answer.AnswerID {
				t.Fatalf("answer lost after restart: %+v", receipts.Items)
			}
			check(receipts.Items[i])
			reviewPath := "/api/v1/projects/" + string(scope.ProjectID) + "/channels/" + string(scope.ChannelID) + "/tasks/" + string(task.ID) + "/reviews"
			reviews := libraryResponse[domain.Page[domain.Review]](t, libraryRequest(t, api, http.MethodGet, reviewPath, "", "", nil), http.StatusOK)
			if len(reviews.Items) != 1 || reviews.Items[0].ReviewInput != *input.Review || (reviews.Items[0].RepairTaskID != "") != tc.repair {
				t.Fatalf("expected the formal review and its actual repair result, got %+v", reviews.Items)
			}
		})
	}
}

func scopedDecisionList(scope domain.Scope) string {
	return "/api/v1/me/pending-decisions?project_id=" + string(scope.ProjectID) + "&channel_id=" + string(scope.ChannelID) + "&thread_id=" + string(scope.ThreadID)
}

func reopenDecisionREST(t *testing.T, f fixture) *http.Server {
	t.Helper()
	project, err := f.s.Project(f.ctx, f.scope.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(project.RootPath, "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := platform.New(platform.Config{DataDir: filepath.Join(project.RootPath, "data")}, db, f.p)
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
