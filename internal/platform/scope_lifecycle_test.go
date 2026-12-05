package platform_test

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestProjectChannelLifecycleHTTP(t *testing.T) {
	f := newFixture(t)
	service := libraryAPI(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	channel := project + "/channels/" + string(f.scope.ChannelID)
	call := func(method, path, key string, payload any, status int) string {
		t.Helper()
		response := libraryRequest(t, service, method, path, key, "", payload)
		if response.Code != status {
			t.Fatalf("%s %s status %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		return response.Body.String()
	}
	patch := func(path, key string, payload any, status int) string {
		t.Helper()
		return call(http.MethodPatch, path, key, payload, status)
	}
	msg := map[string]any{"content": "历史依然可查", "routing": "public"}
	call(http.MethodPost, channel+"/messages", "old-message", msg, http.StatusCreated)
	updated := patch(project, "edit-project", map[string]any{"name": "  改名项目  ", "description": "项目描述"}, http.StatusOK)
	if strings.Contains(updated, "  改名项目  ") || !strings.Contains(updated, "项目描述") {
		t.Fatalf("project edit: %s", updated)
	}
	patch(channel, "edit-channel", map[string]any{"name": "改名频道", "description": "频道描述"}, http.StatusOK)
	body := map[string]bool{"archived": true}
	archived := patch(channel, "archive-channel", body, http.StatusOK)
	if !strings.Contains(archived, "archived_at") || patch(channel, "archive-channel", body, http.StatusOK) != archived {
		t.Fatalf("archive did not preserve the original receipt: %s", archived)
	}
	if history := call(http.MethodGet, channel+"/messages", "", nil, http.StatusOK); !strings.Contains(history, "历史依然可查") {
		t.Fatalf("missing retained history: %s", history)
	}
	if rejected := call(http.MethodPost, channel+"/messages", "archived-post", msg, http.StatusConflict); !strings.Contains(rejected, "已归档") {
		t.Fatalf("missing readable archive error: %s", rejected)
	}
	call(http.MethodPost, channel+"/messages", "archived-route", map[string]string{"content": "请运行新任务"}, http.StatusConflict)
	call(http.MethodPost, channel+"/tasks", "archived-task", map[string]string{"title": "任务", "acceptance": "确认"}, http.StatusConflict)
	patch(project, "archive-project", body, http.StatusOK)
	call(http.MethodPost, project+"/channels", "archived-channel-create", map[string]string{"name": "新频道"}, http.StatusConflict)
	patch(channel, "restore-while-project-archived", map[string]bool{"archived": false}, http.StatusConflict)
	patch(project, "restore-project", map[string]bool{"archived": false}, http.StatusOK)
	stillArchived := call(http.MethodGet, channel, "", nil, http.StatusOK)
	if !strings.Contains(stillArchived, "archived_at") {
		t.Fatalf("restoring the project restored an independently archived channel: %s", stillArchived)
	}
	patch(channel, "restore-channel", map[string]bool{"archived": false}, http.StatusOK)
	call(http.MethodPost, channel+"/messages", "resumed-post", map[string]string{"content": "恢复后发言", "routing": "public"}, http.StatusCreated)
	audit, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	var edits, archives, restores, changedNames int
	err = audit.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type LIKE '%_edited'),
		count(*) FILTER (WHERE event_type LIKE '%_archived'),
		count(*) FILTER (WHERE event_type LIKE '%_restored'),
		count(*) FILTER (WHERE json_extract(payload_json,'$.after.name') IN ('改名项目','改名频道'))
		FROM audit_events WHERE project_id=? AND actor_id=? AND entity_type IN ('project','channel')`, f.scope.ProjectID, domain.LocalUser).
		Scan(&edits, &archives, &restores, &changedNames)
	if err != nil || edits != 2 || archives != 2 || restores != 2 || changedNames != 6 {
		t.Fatalf("audit edits=%d archives=%d restores=%d names=%d: %v", edits, archives, restores, changedNames, err)
	}
}

func TestScopeArchiveRejectsActiveRunAndLeavesSiblingAvailable(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "运行成员", domain.Permanent)
	sibling, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "独立频道"}, key("sibling"))
	if err != nil {
		t.Fatal(err)
	}
	running, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "scope-test"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		close(running)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, NativeSessionID: "scope-test"}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "运行中", Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{member.ID}}, key("running"))
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture run never entered the active state")
	}
	service := libraryAPI(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	archive := map[string]bool{"archived": true}
	for _, path := range []string{project, project + "/channels/" + string(f.scope.ChannelID)} {
		resp := libraryRequest(t, service, http.MethodPatch, path, "deny-active", "", archive)
		if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "活跃运行") {
			t.Fatalf("active archive: HTTP %d %s", resp.Code, resp.Body)
		}
	}
	resp := libraryRequest(t, service, http.MethodPatch, project+"/channels/"+string(sibling.ID), "archive-sibling", "", archive)
	if resp.Code != http.StatusOK {
		t.Fatalf("unrelated channel archive: HTTP %d %s", resp.Code, resp.Body)
	}
}

func TestScopeArchivePreservesUnreconciledWorktreeApplication(t *testing.T) {
	f := newFixture(t)
	record := func(state domain.WorktreeApplicationState) {
		t.Helper()
		err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.InsertAudit(domain.AuditEvent{ID: domain.ID(state), Scope: f.scope, ActorID: domain.LocalUser,
				Type: "worktree_application", EntityType: "worktree", EntityID: "attempt", CreatedAt: time.Now().UTC(),
				Payload: []byte(`{"state":"` + string(state) + `"}`)})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	record(domain.WorktreeApplicationConfirmed)
	h := sliceRoutes(t, f)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	channel := channelAPI(f.scope)
	body := map[string]bool{"archived": true}
	sliceRequest(t, h, http.MethodPatch, project, body, "deny-unsettled-project", http.StatusConflict, nil)
	sliceRequest(t, h, http.MethodPatch, channel, body, "deny-unsettled-channel", http.StatusConflict, nil)
	record(domain.WorktreeApplicationApplied)
	sliceRequest(t, h, http.MethodPatch, channel, body, "archive-settled-channel", http.StatusOK, nil)
}

func TestInheritedScopeArchiveSuspendsPendingWakeup(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "待派工成员", domain.Permanent)
	f.message(t, domain.MessageInput{Content: "待发送", Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{member.ID}}, key("prepare wakeup"))
	wakeups := func() []domain.Wakeup {
		t.Helper()
		var rows []domain.Wakeup
		err := f.db.View(f.ctx, func(tx domain.Reader) error {
			var err error
			rows, err = tx.WakeupQueue(10, domain.Wakeup{})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	first := wakeups()
	if len(first) != 1 {
		t.Fatalf("expected one scheduled wakeup, got %v", first)
	}
	archived := true
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("archive project with queue")); err != nil {
		t.Fatal(err)
	}
	if rows := wakeups(); len(rows) != 0 {
		t.Fatalf("archived channel is still dispatchable: %v", rows)
	}
	archived = false
	if _, err := f.s.UpdateProject(f.ctx, f.scope.ProjectID, domain.ScopeUpdate{Archived: &archived}, key("restore project with queue")); err != nil {
		t.Fatal(err)
	}
	rows := wakeups()
	if len(rows) != 1 || rows[0].ID != first[0].ID {
		t.Fatalf("restore did not preserve pending wakeup %q: %v", first[0].ID, rows)
	}
}
