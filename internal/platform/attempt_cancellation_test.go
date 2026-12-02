package platform_test

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestCancelOfflineAttemptBeforeTurn(t *testing.T) {
	dir := t.TempDir()
	p := &schedulerProbe{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	open := func() fixture {
		t.Helper()
		db, err := store.Open(filepath.Join(dir, "workspace.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data")}, db, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := s.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		return fixture{ctx: t.Context(), s: s, db: db, p: p.testProvider}
	}
	f := open()
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "取消离线执行"}, key("cancel project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "测试"}, key("cancel channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "离线成员", Role: "协作", ProviderID: "transitioning"}, key("offline member"))
	if err != nil {
		t.Fatal(err)
	}
	h := sliceRoutes(t, f)
	task := sliceTask(t, h, f, "等待执行的任务", nil)
	sliceAssign(t, f, task, member, false)
	startPath := channelAPI(f.scope) + "/tasks/" + string(task.ID) + "/attempts"
	var first domain.Attempt
	startReply := sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "original-start", http.StatusCreated, &first)
	if first.State != domain.RunStarting || first.TurnID != "" {
		t.Fatalf("offline start = %+v, want starting without a turn", first)
	}
	var wakeups []domain.Wakeup
	if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
		wakeups, err = r.WakeupQueue(10, domain.Wakeup{})
		return err
	}); err != nil || len(wakeups) != 1 || wakeups[0].AttemptID != first.ID {
		t.Fatalf("expected one pending wakeup for the original attempt, got %+v, %v", wakeups, err)
	}
	cancelPath := "/api/v1/projects/" + string(project.ID) + "/attempts/" + string(first.ID) + "/cancel"
	var canceled domain.Attempt
	cancelReply := sliceRequest(t, h, http.MethodPost, cancelPath, nil, "cancel", http.StatusAccepted, &canceled)
	if canceled.ID != first.ID || canceled.State != domain.RunAborted || canceled.TurnID != "" || canceled.CancelRequestedAt == nil {
		t.Fatalf("offline cancellation state = %s (turn %q), want aborted with a cancellation timestamp and no turn", canceled.State, canceled.TurnID)
	}
	assertCanceled := func(f fixture, h http.Handler) {
		t.Helper()
		var attempts domain.Page[domain.Attempt]
		sliceRequest(t, h, http.MethodGet, startPath, nil, "", http.StatusOK, &attempts)
		if len(attempts.Items) != 1 || attempts.Items[0].ID != first.ID || attempts.Items[0].State != domain.RunAborted || attempts.Items[0].TurnID != "" {
			t.Fatalf("persisted attempts = %+v, want only the original aborted attempt", attempts.Items)
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			w, err := r.Wakeup(wakeups[0].ID)
			if err == nil && w.State != domain.WakeupSuppressed {
				t.Errorf("original wakeup = %s, want suppressed", w.State)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertReplay := func(h http.Handler) {
		t.Helper()
		if got := sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "original-start", http.StatusCreated, nil); got != startReply {
			t.Fatalf("replayed start = %s, want %s", got, startReply)
		}
		if got := sliceRequest(t, h, http.MethodPost, cancelPath, nil, "cancel", http.StatusAccepted, nil); got != cancelReply {
			t.Fatalf("replayed cancellation = %s, want %s", got, cancelReply)
		}
	}
	assertReplay(h)
	assertCanceled(f, h)
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	f = open()
	h = sliceRoutes(t, f)
	assertCanceled(f, h)
	assertReplay(h)
	var replacement domain.Attempt
	sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "replacement-start", http.StatusCreated, &replacement)
	if replacement.ID == first.ID || replacement.State != domain.RunStarting || replacement.TurnID != "" {
		t.Fatalf("replacement = %+v, want a new queued attempt while the provider is offline", replacement)
	}

	p.ready.Store(true)
	sliceRequest(t, h, http.MethodPost, "/api/v1/providers/reprobe", nil, "reprobe", http.StatusOK, nil)
	if req := nextRun(t, f.p); req.ProviderID != member.ProviderID {
		t.Fatalf("provider ran %q, want %q", req.ProviderID, member.ProviderID)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, scope, member.ID, domain.PageQuery{})
		return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded &&
			runs.Items[0].Attempt != nil && runs.Items[0].Attempt.ID == replacement.ID
	})
	var attempts domain.Page[domain.Attempt]
	sliceRequest(t, h, http.MethodGet, startPath, nil, "", http.StatusOK, &attempts)
	if len(attempts.Items) != 2 {
		t.Fatalf("persisted attempts = %+v, want exactly the original and replacement", attempts.Items)
	}
}

func TestCompletePendingCancellationWithoutTurn(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	task := sliceTask(t, h, f, "已请求取消的任务", nil)
	sliceAssign(t, f, task, f.member(t, "执行者", domain.Permanent), false)
	startPath := channelAPI(f.scope) + "/tasks/" + string(task.ID) + "/attempts"
	var attempt domain.Attempt
	sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "start", http.StatusCreated, &attempt)
	requestedAt := attempt.UpdatedAt
	attempt.State, attempt.CancelRequestedAt = domain.RunCancelRequested, &requestedAt
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveAttempt(attempt) }); err != nil {
		t.Fatal(err)
	}
	cancelPath := "/api/v1/projects/" + string(f.scope.ProjectID) + "/attempts/" + string(attempt.ID) + "/cancel"
	var canceled domain.Attempt
	sliceRequest(t, h, http.MethodPost, cancelPath, nil, "complete-pending-cancellation", http.StatusAccepted, &canceled)
	if canceled.State != domain.RunAborted || canceled.TurnID != "" || canceled.CancelRequestedAt == nil || !canceled.CancelRequestedAt.Equal(requestedAt) {
		t.Fatalf("cancellation = %+v, want aborted without a turn and with the original cancellation timestamp", canceled)
	}
}
