package platform_test

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/store"
)

func TestCancelOfflineAttemptBeforeTurn(t *testing.T) {
	testCancelOfflineAttemptBeforeTurn(t, false)
}

func TestCancelTaskWithOfflineAttemptBeforeTurn(t *testing.T) {
	testCancelOfflineAttemptBeforeTurn(t, true)
}

func openOfflineAttemptFixture(t *testing.T, dir string, p *schedulerProbe) fixture {
	t.Helper()
	f := prepareOfflineAttemptFixture(t, dir, p)
	if err := f.s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

func prepareOfflineAttemptFixture(t *testing.T, dir string, p *schedulerProbe) fixture {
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
	s, err := platform.New(platform.Config{DataDir: filepath.Join(dir, "data"), MessageRouter: testMessageRouter(fixtureDiscussion)}, db, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture{ctx: t.Context(), s: s, db: db, p: p.testProvider}
}

func testCancelOfflineAttemptBeforeTurn(t *testing.T, enclosingTask bool) {
	t.Helper()
	dir := t.TempDir()
	p := &schedulerProbe{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	f := openOfflineAttemptFixture(t, dir, p)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "取消离线执行"}, key("cancel project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "测试"}, key("cancel channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	f.scope = scope
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "离线成员", Role: "协作", ProviderID: "transitioning"}, key("offline member"))
	if err != nil {
		t.Fatal(err)
	}
	h := sliceRoutes(t, f)
	task := sliceTask(t, h, f, "等待执行的任务", nil)
	sliceAssign(t, f, task, member, false)
	taskPath := channelAPI(scope) + "/tasks/" + string(task.ID)
	startPath := taskPath + "/attempts"
	runsPath := "/api/v1/me/agent-runs?project_id=" + string(project.ID) + "&channel_id=" + string(channel.ID)
	assertNoRuns := func(h http.Handler) {
		t.Helper()
		var runs domain.Page[domain.AgentRun]
		sliceRequest(t, h, http.MethodGet, runsPath, nil, "", http.StatusOK, &runs)
		if len(runs.Items) != 0 {
			t.Fatalf("GET agent-runs returned %d turns before provider readiness, want zero", len(runs.Items))
		}
		t.Log("GET agent-runs 200: zero turns")
	}
	var first domain.Attempt
	startReply := sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "original-start", http.StatusCreated, &first)
	if first.State != domain.RunStarting || first.TurnID != "" {
		t.Fatalf("offline start = %+v, want starting without a turn", first)
	}
	t.Logf("POST attempts 201: state=%s, turn=%q", first.State, first.TurnID)
	assertNoRuns(h)
	var wakeups []domain.Wakeup
	if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
		wakeups, err = r.WakeupQueue(10, domain.Wakeup{})
		return err
	}); err != nil || len(wakeups) != 1 || wakeups[0].AttemptID != first.ID {
		t.Fatalf("expected one pending wakeup for the original attempt, got %+v, %v", wakeups, err)
	}
	cancelPath := "/api/v1/projects/" + string(project.ID) + "/attempts/" + string(first.ID) + "/cancel"
	scopePath := channelAPI(scope)
	sliceRequest(t, h, http.MethodPatch, scopePath, map[string]bool{"archived": true}, "archive", http.StatusOK, nil)
	sliceRequest(t, h, http.MethodPost, cancelPath, nil, "archive-cancel", http.StatusConflict, nil)
	sliceRequest(t, h, http.MethodPatch, scopePath, map[string]bool{"archived": false}, "restore", http.StatusOK, nil)
	var cancelBody any
	var cancelReply string
	if enclosingTask {
		cancelPath = taskPath + "/cancel"
		cancelBody = map[string]string{"reason": "停止任务"}
		var canceled domain.Task
		cancelReply = sliceRequest(t, h, http.MethodPost, cancelPath, cancelBody, "cancel", http.StatusAccepted, &canceled)
		if canceled.ID != task.ID || canceled.Status != domain.TaskCancelled || canceled.CancelledAt == nil {
			t.Fatalf("task cancellation = %+v, want the cancelled task", canceled)
		}
		t.Logf("POST task cancel 202: status=%s", canceled.Status)
	} else {
		var canceled domain.Attempt
		cancelReply = sliceRequest(t, h, http.MethodPost, cancelPath, cancelBody, "cancel", http.StatusAccepted, &canceled)
		if canceled.ID != first.ID || canceled.State != domain.RunAborted || canceled.TurnID != "" || canceled.CancelRequestedAt == nil {
			t.Fatalf("offline cancellation state = %s (turn %q), want aborted with a cancellation timestamp and no turn", canceled.State, canceled.TurnID)
		}
	}
	assertCanceled := func(f fixture, h http.Handler) {
		t.Helper()
		assertNoRuns(h)
		var attempts domain.Page[domain.Attempt]
		sliceRequest(t, h, http.MethodGet, startPath, nil, "", http.StatusOK, &attempts)
		if len(attempts.Items) != 1 || attempts.Items[0].ID != first.ID {
			t.Fatalf("GET attempts returned %+v, want only the original attempt", attempts.Items)
		}
		a := attempts.Items[0]
		if a.State != domain.RunAborted || a.TurnID != "" || a.CancelRequestedAt == nil {
			t.Fatalf("GET attempts 200: state=%s, turn=%q, cancellation recorded=%t; want aborted without a turn and with a cancellation timestamp",
				a.State, a.TurnID, a.CancelRequestedAt != nil)
		}
		t.Logf("GET attempts 200: state=%s, turn=%q, cancellation recorded", a.State, a.TurnID)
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
		if got := sliceRequest(t, h, http.MethodPost, cancelPath, cancelBody, "cancel", http.StatusAccepted, nil); got != cancelReply {
			t.Fatalf("replayed cancellation = %s, want %s", got, cancelReply)
		}
		t.Log("POST attempts and cancel with their original keys returned the original receipts")
	}
	assertCanceled(f, h)
	assertReplay(h)
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	f = openOfflineAttemptFixture(t, dir, p)
	f.scope = scope
	h = sliceRoutes(t, f)
	t.Log("reopened the SQLite database and restarted the service with the provider still offline")
	assertCanceled(f, h)
	assertReplay(h)
	replacementPath := startPath
	wantAttempts := 2
	if enclosingTask {
		sliceRequest(t, h, http.MethodPost, startPath, domain.AttemptInput{}, "fresh-start", http.StatusForbidden, nil)
		replacementTask := sliceTask(t, h, f, "另一个可以执行的任务", nil)
		sliceAssign(t, f, replacementTask, member, false)
		replacementPath = channelAPI(scope) + "/tasks/" + string(replacementTask.ID) + "/attempts"
		wantAttempts = 1
	}
	var replacement domain.Attempt
	sliceRequest(t, h, http.MethodPost, replacementPath, domain.AttemptInput{}, "replacement-start", http.StatusCreated, &replacement)
	if replacement.ID == first.ID || replacement.State != domain.RunStarting || replacement.TurnID != "" {
		t.Fatalf("replacement = %+v, want a new queued attempt while the provider is offline", replacement)
	}

	p.ready.Store(true)
	sliceRequest(t, h, http.MethodPost, "/api/v1/providers/reprobe", nil, "reprobe", http.StatusOK, nil)
	if req := nextRun(t, f.p); req.ProviderID != member.ProviderID {
		t.Fatalf("provider ran %q, want %q", req.ProviderID, member.ProviderID)
	}
	waitFor(t, func() bool {
		var runs domain.Page[domain.AgentRun]
		sliceRequest(t, h, http.MethodGet, runsPath, nil, "", http.StatusOK, &runs)
		return len(runs.Items) == 1 && runs.Items[0].State == domain.RunSucceeded &&
			runs.Items[0].Attempt != nil && runs.Items[0].Attempt.ID == replacement.ID
	})
	t.Log("POST providers/reprobe 200 and GET agent-runs 200: only the eligible attempt ran")
	var attempts domain.Page[domain.Attempt]
	sliceRequest(t, h, http.MethodGet, startPath, nil, "", http.StatusOK, &attempts)
	if len(attempts.Items) != wantAttempts {
		t.Fatalf("persisted attempts = %+v, want %d", attempts.Items, wantAttempts)
	}
	if enclosingTask && (attempts.Items[0].ID != first.ID || attempts.Items[0].State != domain.RunAborted || attempts.Items[0].TurnID != "") {
		t.Fatalf("original attempt after the provider became ready = %+v, want still aborted without a turn", attempts.Items[0])
	}
}

func TestCancelOfflineChatAttemptBeforeTurn(t *testing.T) {
	for _, tc := range []struct {
		name          string
		recordedAbort bool
	}{
		{name: "cancel"},
		{name: "previously_canceled", recordedAbort: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testCancelOfflineChatAttemptBeforeTurn(t, tc.recordedAbort) })
	}
}

func testCancelOfflineChatAttemptBeforeTurn(t *testing.T, recordedAbort bool) {
	t.Helper()
	dir := t.TempDir()
	p := &schedulerProbe{testProvider: &testProvider{runs: make(chan domain.RunRequest, 8)}}
	p.ready.Store(true)
	f := prepareOfflineAttemptFixture(t, dir, p)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "取消聊天任务的执行"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "协作"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	worker, err := f.s.SaveMember(f.ctx, scope, "", domain.MemberInput{Name: "离线成员", Role: "报告", ProviderID: "transitioning"}, key("worker"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SavePolicy(f.ctx, scope, domain.PolicyInput{Enabled: true, AllowPreparation: true, AllowAutoText: true}, key("policy")); err != nil {
		t.Fatal(err)
	}
	h := sliceRoutes(t, f)
	base := channelAPI(scope)
	chat := func(content, requestKey string) domain.MessageResult {
		t.Helper()
		var sent domain.MessageResult
		scripted := routeFixtureHTTP(f, h, fixtureRouteSpec{Intent: routeproposal.NewWork, Goal: content})
		sliceRequest(t, scripted, http.MethodPost, base+"/messages", domain.MessageInput{Content: content}, requestKey, http.StatusCreated, &sent)
		if sent.Task == nil || sent.Task.AssigneeMemberID != worker.ID {
			t.Fatalf("chat was not admitted for the offline member: %+v", sent)
		}
		return sent
	}
	sent := chat("请写导出故障的报告", "admit")
	other := chat("请写告警回顾的报告", "admit-other")
	p.ready.Store(false)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	attemptsPath := base + "/tasks/" + string(sent.Task.ID) + "/attempts"
	var first domain.Attempt
	started := sliceRequest(t, h, http.MethodPost, attemptsPath, domain.AttemptInput{}, "start", http.StatusCreated, &first)
	if first.State != domain.RunStarting || first.TurnID != "" {
		t.Fatalf("offline execution = %+v, want starting without a turn", first)
	}
	var original, explicit domain.Wakeup
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		pending, err := r.WakeupQueue(10, domain.Wakeup{})
		for _, w := range pending {
			if w.TaskID != sent.Task.ID || w.AssignmentID != first.AssignmentID || w.MemberID != worker.ID {
				continue
			}
			switch {
			case w.Reason == "authorized_work" && w.AttemptID == "":
				original = w
			case w.Reason == "start_attempt" && w.AttemptID == first.ID:
				explicit = w
			}
		}
		return err
	}); err != nil || original.ID == "" || explicit.ID == "" {
		t.Fatalf("expected both pending wakeups for the offline assignment, got %q and %q, %v", original.ID, explicit.ID, err)
	}
	cancelPath := "/api/v1/projects/" + string(scope.ProjectID) + "/attempts/" + string(first.ID) + "/cancel"
	var canceled domain.Attempt
	var canceledReply string
	if recordedAbort {
		at := time.Now().UTC()
		canceled = first
		canceled.State, canceled.CancelRequestedAt, canceled.UpdatedAt = domain.RunAborted, &at, at
		explicit.State, explicit.UpdatedAt = domain.WakeupSuppressed, at
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			if err := tx.SaveAttempt(canceled); err != nil {
				return err
			}
			return tx.SaveWakeup(explicit)
		}); err != nil {
			t.Fatal(err)
		}
	} else {
		canceledReply = sliceRequest(t, h, http.MethodPost, cancelPath, nil, "cancel", http.StatusAccepted, &canceled)
		if canceled.ID != first.ID || canceled.State != domain.RunAborted || canceled.TurnID != "" || canceled.CancelRequestedAt == nil {
			t.Fatalf("cancellation = %+v, want the original attempt aborted without a turn", canceled)
		}
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			for _, id := range []domain.ID{original.ID, explicit.ID} {
				w, err := r.Wakeup(id)
				if err != nil {
					return err
				}
				if w.State != domain.WakeupSuppressed {
					t.Errorf("%s wakeup after cancel = %s, want suppressed", w.Reason, w.State)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(f.s.Close(), f.db.Close()); err != nil {
		t.Fatal(err)
	}
	f = openOfflineAttemptFixture(t, dir, p)
	h = sliceRoutes(t, f)
	if got := sliceRequest(t, h, http.MethodPost, attemptsPath, domain.AttemptInput{}, "start", http.StatusCreated, nil); got != started {
		t.Fatalf("replayed start = %s, want %s", got, started)
	}
	if !recordedAbort {
		if got := sliceRequest(t, h, http.MethodPost, cancelPath, nil, "cancel", http.StatusAccepted, nil); got != canceledReply {
			t.Fatalf("replayed cancel = %s, want %s", got, canceledReply)
		}
	}
	var history domain.Page[domain.Message]
	sliceRequest(t, h, http.MethodGet, base+"/messages?message_id="+string(sent.Message.ID), nil, "", http.StatusOK, &history)
	if len(history.Items) != 1 || history.Items[0].ID != sent.Message.ID || history.Items[0].Content != sent.Message.Content {
		t.Fatalf("original chat message after cancellation = %+v", history.Items)
	}
	p.ready.Store(true)
	sliceRequest(t, h, http.MethodPost, "/api/v1/providers/reprobe", nil, "reprobe", http.StatusOK, nil)
	otherAttempts := base + "/tasks/" + string(other.Task.ID) + "/attempts"
	readAttempts := func(path string) []domain.Attempt {
		t.Helper()
		var attempts domain.Page[domain.Attempt]
		sliceRequest(t, h, http.MethodGet, path, nil, "", http.StatusOK, &attempts)
		return attempts.Items
	}
	waitFor(t, func() bool {
		var wake domain.Wakeup
		if err := f.db.View(f.ctx, func(r domain.Reader) (err error) {
			wake, err = r.Wakeup(original.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		unrelated := readAttempts(otherAttempts)
		return (wake.State == domain.WakeupSuppressed || wake.State == domain.WakeupSettled) &&
			len(unrelated) == 1 && unrelated[0].State == domain.RunSucceeded
	})
	if got := readAttempts(attemptsPath); len(got) != 1 || got[0].ID != canceled.ID || got[0].State != domain.RunAborted ||
		got[0].TurnID != "" || got[0].CancelRequestedAt == nil || !got[0].CancelRequestedAt.Equal(*canceled.CancelRequestedAt) {
		t.Fatalf("provider recovery left these attempts for the canceled work: %+v; want only the original abort", got)
	}
	t.Log("provider recovery ran the unrelated task and kept the original abort receipt")
	var replacement domain.Attempt
	sliceRequest(t, h, http.MethodPost, attemptsPath, domain.AttemptInput{}, "restart", http.StatusCreated, &replacement)
	waitFor(t, func() bool {
		got := readAttempts(attemptsPath)
		return len(got) == 2 && got[0].ID == replacement.ID && got[0].State == domain.RunSucceeded &&
			got[1].ID == first.ID && got[1].State == domain.RunAborted
	})
	t.Log("a separately requested restart succeeded")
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
