package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestHardDeleteMigrationRetainsR7WALAndAuditIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r7.db")
	legacy, err := sql.Open("sqlite", path)
	requireOK(t, err)
	defer legacy.Close()
	legacy.SetMaxOpenConns(1)
	_, err = legacy.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA foreign_keys=ON`)
	requireOK(t, err)
	seed, err := legacy.BeginTx(t.Context(), nil)
	requireOK(t, err)
	defer seed.Rollback()
	_, err = seed.Exec(targetSchemaSQL)
	requireOK(t, err)
	_, err = seed.Exec(`
		INSERT INTO schema_meta(key,value) VALUES('schema_family','target_v1'),('schema_revision','r7');
		INSERT INTO workspaces(id,name,is_default) VALUES('workspace-default','原工作区',1);
		INSERT INTO execution_nodes(id,is_default) VALUES('my-node',1);
		INSERT INTO projects(id,workspace_id,name,node_id,created_at,archived_at)
			VALUES('old-project','workspace-default','原项目','my-node','2026-12-04T00:00:00Z','2026-12-05T00:00:00Z');
		INSERT INTO channels(id,project_id,name,created_at,archived_at)
			VALUES('old-channel','old-project','原频道','2026-12-04T00:00:00Z','2026-12-05T00:00:00Z');
		INSERT INTO threads(id,project_id,channel_id,topic_key,title,created_at)
			VALUES('topic','old-project','old-channel','old-topic','原主题','2026-12-04T00:00:00Z');
		INSERT INTO messages(sequence,id,project_id,channel_id,thread_id,sender_id,source_kind,content,created_at)
			VALUES(90,'old-message','old-project','old-channel','topic','user','local_user_chat','original','2026-12-04T00:00:00Z');
		INSERT INTO audit_events(seq,id,project_id,channel_id,actor_id,event_type,entity_type,entity_id,payload_json,created_at)
			VALUES(931,'original-audit','old-project','old-channel','user','old-event','message','old-message','{ "value" : "原值" }','2026-12-04T00:00:00Z');
		INSERT INTO audit_events(id,project_id,channel_id,actor_id,event_type,entity_type,entity_id,payload_json,created_at)
			VALUES('original-route','old-project','old-channel','platform','chat_route_reserved','message_route','old-message','{}','2026-12-04T00:00:00Z');
	`)
	requireOK(t, err)
	_, err = seed.Exec(`INSERT INTO idempotency_keys(operation,actor_id,scope_id,idempotency_key,payload_sha256,record_id,result_json,created_at)
			VALUES('send_message','user','old-channel','old-key',?,'old-message','{"message":{"content":"old-content"}}','2026-12-04T00:00:00Z');
	`, strings.Repeat("a", 64))
	requireOK(t, err)
	requireOK(t, seed.Commit())
	db, err := Open(path)
	requireOK(t, err)
	defer db.Close()
	scope := domain.Scope{ProjectID: "old-project", ChannelID: "old-channel"}
	event := domain.AuditEvent{
		ID: "receipt", Scope: scope, ActorID: domain.LocalUser, Type: "scope_hard_deleted",
		EntityType: "channel", EntityID: scope.ChannelID, Payload: []byte(`{}`), CreatedAt: time.Now().UTC(),
	}
	requireOK(t, db.Update(t.Context(), func(tx domain.Transaction) error { return tx.PurgeScope(event, "原频道") }))
	requireOK(t, db.Update(t.Context(), func(r domain.Transaction) error {
		pending, err := r.PendingMessageRoutes(domain.Scope{}, 10)
		if err != nil || len(pending) != 0 {
			t.Fatalf("a completed r7 route was scheduled after deletion: %+v, %v", pending, err)
		}
		busy, err := r.ScopeBusy(domain.Scope{ProjectID: scope.ProjectID})
		if err != nil || busy {
			t.Fatalf("deleting the old channel left its project busy: %v, %v", busy, err)
		}
		prior, err := r.Idempotency(domain.IdempotencyRecord{
			Operation: "send_message", ActorID: domain.LocalUser, ScopeID: scope.ChannelID,
			Key: "old-key", PayloadSHA256: strings.Repeat("a", 64),
		})
		if prior != nil || !errors.Is(err, domain.NotFound) {
			t.Fatalf("an erased r7 result could be replayed: %+v, %v", prior, err)
		}
		return nil
	}))
	var revision, payload, node string
	var seq, ceiling int
	requireOK(t, db.readDB.QueryRow(`SELECT
		(SELECT value FROM schema_meta WHERE key='schema_revision'),
		(SELECT node_id FROM projects WHERE id='old-project'),
		payload_json,seq,
		(SELECT value FROM sequence_high_water WHERE name='messages')
		FROM audit_events WHERE id='original-audit'`).Scan(&revision, &node, &payload, &seq, &ceiling))
	if revision != TargetSchemaRev || node != "my-node" || payload != `{ "value" : "原值" }` || seq != 931 || ceiling != 90 {
		t.Fatalf("old audit/identity changed: rev=%q node=%q payload=%q seq=%d ceiling=%d", revision, node, payload, seq, ceiling)
	}
	_, err = db.writeDB.Exec(`INSERT INTO channels(id,project_id,name,created_at)
		VALUES('old-channel','old-project','复用旧标识','2026-12-05T00:00:00Z')`)
	if err == nil {
		t.Fatal("the permanent channel identity allowed ID reuse")
	}
	_, err = db.writeDB.Exec(`DELETE FROM audit_events WHERE id='original-audit'`)
	if err == nil {
		t.Fatal("hard deletion weakened audit immutability")
	}
}
