package platform_test

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestHardDeleteScopeRetainsAuditAndProtectsLiveReferences(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	neighbor := sliceChannel(t, f, false)
	project := "/api/v1/projects/" + string(f.scope.ProjectID)
	channel := channelAPI(f.scope)
	neighborHTTP := channelAPI(neighbor.scope)
	deleteChannel := domain.ScopeDeleteInput{ConfirmName: "群"}

	sourceMsg := domain.MessageInput{Content: "irretrievable channel record", Routing: domain.RoutePublic}
	var sourceResult domain.MessageResult
	sliceRequest(t, h, http.MethodPost, channel+"/messages", sourceMsg, "source-message", 201, &sourceResult)
	routed := domain.MessageInput{Content: "请讨论即将删除的路由样本"}
	sliceRequest(t, h, http.MethodPost, channel+"/messages", routed, "source-routed-message", 201, nil)
	var activeNeighbor domain.MessageResult
	sliceRequest(t, h, http.MethodPost, neighborHTTP+"/messages",
		domain.MessageInput{Content: "neighbor message", Routing: domain.RoutePublic}, "prior-neighbor", 201, &activeNeighbor)
	sliceRequest(t, h, http.MethodPost, channel+"/messages",
		domain.MessageInput{Content: "latest from removed scope", Routing: domain.RoutePublic}, "latest-source", 201, &sourceResult)
	var renamed domain.Channel
	sliceRequest(t, h, http.MethodPatch, channel, map[string]string{"description": "保存不可变审计"}, "edit", 200, &renamed)
	sliceRequest(t, h, http.MethodDelete, channel, domain.ScopeDeleteInput{ConfirmName: "群 "}, "wrong-name", 412, nil)
	sliceRequest(t, h, http.MethodDelete, channel, deleteChannel, "", 400, nil)

	worker := f.member(t, "合成运行成员", domain.Permanent)
	upstream := sliceTask(t, h, f, "目标任务", nil)
	attempt := sliceAssign(t, f, upstream, worker, true)
	raw, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	update := func(query string, args ...any) {
		t.Helper()
		if _, err := raw.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, state := range []domain.RunState{domain.RunRunning, domain.RunCancelRequested, domain.RunUnknown} {
		update(`UPDATE attempts SET state=? WHERE id=?`, state, attempt.ID)
		if body := sliceRequest(t, h, http.MethodDelete, channel, deleteChannel, "same-guard-key", 409, nil); !strings.Contains(body, "未完成对账") {
			t.Fatalf("missing deletion guard text: %s", body)
		}
	}
	update(`UPDATE attempts SET state='succeeded',worktree_state='active',worktree_path='/synthetic/private',
		worktree_base_commit='fixture' WHERE id=?`, attempt.ID)
	if body := sliceRequest(t, h, http.MethodDelete, project, domain.ScopeDeleteInput{ConfirmName: "测试"}, "block-tree", 409, nil); !strings.Contains(body, "清理") {
		t.Fatalf("missing active worktree guard text: %s", body)
	}
	update(`UPDATE attempts SET worktree_state='released' WHERE id=?`, attempt.ID)
	sliceRequest(t, h, http.MethodPatch, channel, map[string]bool{"archived": true}, "archive", 200, nil)

	var result domain.ScopeDeleteReceipt
	removed := sliceRequest(t, h, http.MethodDelete, channel, deleteChannel, "same-guard-key", 200, &result)
	if result.Scope != f.scope || result.AuditID == "" {
		t.Fatalf("delete result %+v", result)
	}
	if replay := sliceRequest(t, h, http.MethodDelete, channel, deleteChannel, "same-guard-key", 200, nil); replay != removed {
		t.Fatalf("replay changed receipt: %s", replay)
	}
	sliceRequest(t, h, http.MethodDelete, channel, domain.ScopeDeleteInput{ConfirmName: "改名"}, "same-guard-key", 409, nil)
	sliceRequest(t, h, http.MethodGet, channel, nil, "", 404, nil)
	sliceRequest(t, h, http.MethodPost, channel+"/messages", sourceMsg, "source-message", 404, nil)
	sliceRequest(t, h, http.MethodPost, channel+"/messages", routed, "source-routed-message", 404, nil)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		rows, err := r.PendingMessageRoutes(domain.Scope{}, 10)
		if err == nil && len(rows) != 0 {
			t.Errorf("the completed route reappeared after deletion: %+v", rows)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sliceRequest(t, h, http.MethodPatch, project, map[string]bool{"archived": true}, "archive-parent", 200, nil)
	sliceRequest(t, h, http.MethodPatch, project, map[string]bool{"archived": false}, "restore-parent", 200, nil)

	var cleared, originalRoute, eraseReceipt string
	err = raw.QueryRowContext(t.Context(), `SELECT i.result_json,a.event_type,i.erased_by
		FROM idempotency_keys i JOIN audit_events a ON a.entity_id=i.record_id
			AND a.entity_type='message_route' AND a.event_type='chat_route_reserved'
		WHERE i.scope_id=? AND i.idempotency_key='source-routed-message'`, f.scope.ChannelID).
		Scan(&cleared, &originalRoute, &eraseReceipt)
	if err != nil || cleared != "null" || originalRoute != "chat_route_reserved" || eraseReceipt != string(result.AuditID) {
		t.Fatalf("completed erased route state: result=%q original=%q receipt=%q err=%v", cleared, originalRoute, eraseReceipt, err)
	}

	var after domain.MessageResult
	sliceRequest(t, h, http.MethodPost, neighborHTTP+"/messages",
		domain.MessageInput{Content: "new neighbor record", Routing: domain.RoutePublic}, "later-neighbor", 201, &after)
	if after.Message.Sequence <= sourceResult.Message.Sequence {
		t.Fatalf("removed sequence was reused: source=%d new=%d", sourceResult.Message.Sequence, after.Message.Sequence)
	}
	if old := sliceRequest(t, h, http.MethodGet, neighborHTTP+"/messages", nil, "", 200, nil); !strings.Contains(old, activeNeighbor.Message.Content) {
		t.Fatalf("neighbor content was lost: %s", old)
	}
	var audit, messageIndex, fk, permits int
	err = raw.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM audit_events WHERE channel_id=?1 AND (event_type='channel_edited' OR id=?2)),
		(SELECT count(*) FROM search_message_trigram WHERE rowid=?3),
		(SELECT count(*) FROM pragma_foreign_key_check),
		(SELECT count(*) FROM scope_purge_permits)`, f.scope.ChannelID, result.AuditID, sourceResult.Message.Sequence).
		Scan(&audit, &messageIndex, &fk, &permits)
	if err != nil || audit != 2 || messageIndex != 0 || fk != 0 || permits != 0 {
		t.Fatalf("audit=%d deleted term=%d FK=%d permits=%d err=%v", audit, messageIndex, fk, permits, err)
	}

	sentinel := filepath.Join(filepath.Dir(f.databasePath), "owned-by-user.txt")
	if err := os.WriteFile(sentinel, []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	sliceRequest(t, h, http.MethodDelete, project, domain.ScopeDeleteInput{ConfirmName: "测试"}, "delete-project", 200, nil)
	sliceRequest(t, h, http.MethodGet, project, nil, "", 404, nil)
	if body, err := os.ReadFile(sentinel); err != nil || string(body) != "user file" {
		t.Fatalf("project files changed: %q %v", body, err)
	}
}

func TestHardDeleteScopeFreezesCrossScopePinsAndGrants(t *testing.T) {
	f := newFixture(t)
	h := sliceRoutes(t, f)
	source := sliceChannel(t, f, true)
	upstream := sliceTask(t, h, source, "上游待删除", nil)
	version := slicePublish(t, h, source, upstream, "即将删除的授权版本", domain.ArtifactVersion{})
	submission := sliceSubmit(t, h, source, upstream, version)
	pin := slicePin(submission, version)
	downstream := sliceTask(t, h, f, "冻结下游", sliceDependency(source.scope, upstream, &pin))
	member := f.member(t, "接收者", domain.Permanent)
	sliceAssign(t, f, downstream, member, false)
	destination := channelAPI(f.scope)
	grantPath := destination + "/artifact-read-grants"
	in := sliceGrant(source.scope, downstream, member, version)
	var grant domain.ArtifactReadGrant
	sliceRequest(t, h, http.MethodPost, grantPath, in, "shared-grant", 201, &grant)

	sourcePath := "/api/v1/projects/" + string(source.scope.ProjectID)
	var receipt domain.ScopeDeleteReceipt
	sliceRequest(t, h, http.MethodDelete, sourcePath, domain.ScopeDeleteInput{ConfirmName: "来源项目"}, "purge-source", 200, &receipt)
	path := destination + "/tasks/" + string(downstream.ID)
	var refreshed domain.TaskDetails
	sliceRequest(t, h, http.MethodGet, path, nil, "", 200, &refreshed)
	if len(refreshed.Pins) != 1 || refreshed.Pins[0].SourceLossReceipt != receipt.AuditID ||
		refreshed.Pins[0].Pin == nil || *refreshed.Pins[0].Pin != pin {
		t.Fatalf("lost source fact not retained exactly: %+v", refreshed.Pins)
	}
	body := sliceRequest(t, h, http.MethodPost, path+"/attempts", domain.AttemptInput{}, "blocked-start", 409, nil)
	if !strings.Contains(body, "来源已永久删除") {
		t.Fatalf("missing downstream conflict detail: %s", body)
	}
	sliceRequest(t, h, http.MethodPost, grantPath, in, "shared-grant", 404, nil)
	raw, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var state string
	var lost domain.ID
	if err := raw.QueryRowContext(t.Context(), `SELECT status,source_loss_receipt FROM artifact_read_grants WHERE id=?`, grant.ID).
		Scan(&state, &lost); err != nil || state != "revoked" || lost != receipt.AuditID {
		t.Fatalf("lost grant status=%q receipt=%q err=%v", state, lost, err)
	}
}
