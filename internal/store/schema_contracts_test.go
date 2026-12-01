package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func seedContractFixture(t *testing.T, dbPath string) *Store {
	t.Helper()
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	ctx := context.Background()
	stamp := nowUTC()
	stmts := []string{
		`INSERT INTO workspaces(id, name, is_default) VALUES('ws1','WS',1)`,
		`INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at) VALUES('p1','ws1','P1','','/tmp/p1','local','chat_only','` + stamp + `')`,
		`INSERT INTO channels(id, project_id, name, description, created_at) VALUES('c1','p1','general','','` + stamp + `')`,
		`INSERT INTO channels(id, project_id, name, description, created_at) VALUES('c2','p1','ops','','` + stamp + `')`,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, created_at) VALUES('m_temp','p1','c1','Temp Worker','worker','temporary','active','` + stamp + `')`,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, created_at) VALUES('m_coord','p1','c1','Coordinator','coordinator','permanent','active','` + stamp + `')`,
		`INSERT INTO threads(id, project_id, channel_id, topic_key, title, status, created_at) VALUES('th1','p1','c1','topic-1','Topic 1','open','` + stamp + `')`,
		`INSERT INTO threads(id, project_id, channel_id, topic_key, title, status, created_at) VALUES('th2','p1','c1','topic-2','Topic 2','open','` + stamp + `')`,
		`INSERT INTO threads(id, project_id, channel_id, topic_key, title, status, created_at) VALUES('th_c2','p1','c2','topic-c2','Topic C2','open','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(1,'msg1','p1','c1','th1','user','local_user_chat','Original constraint','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, reply_to_message_id, quote_excerpt, quoted_source_kind, created_at) VALUES(2,'msg2','p1','c1','th1','user','local_user_chat','Reply quoting msg1','msg1','Original constraint','local_user_chat','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(3,'msg3','p1','c1','th1','user','local_user_chat','Third request','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(4,'msg_c2','p1','c2','th_c2','user','local_user_chat','Channel 2 preset','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del1','p1','c1','th1','msg1','m_temp','queued','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del2','p1','c1','th1','msg2','m_temp','queued','` + stamp + `')`,
		`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, state, created_at, updated_at) VALUES('wkp1','p1','c1','th1','del1','m_temp','pending','` + stamp + `','` + stamp + `')`,
		`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, state, created_at, updated_at) VALUES('wkp2','p1','c1','th1','del2','m_temp','pending','` + stamp + `','` + stamp + `')`,
		`INSERT INTO sessions(id, project_id, channel_id, thread_id, member_id, provider_id, native_session_id, purpose, created_at, updated_at) VALUES('ses1','p1','c1','th1','m_temp','pi','nat1','worker','` + stamp + `','` + stamp + `')`,
	}
	for _, q := range stmts {
		if _, err := st.Writer().ExecContext(ctx, q); err != nil {
			st.Close()
			t.Fatalf("seedContractFixture(%s) failed: %v", q, err)
		}
	}
	return st
}

func TestTargetV1SchemaObjectCounts(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "counts.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	c, err := InspectSchemaCounts(st.Writer())
	if err != nil {
		t.Fatalf("InspectSchemaCounts failed: %v", err)
	}
	if c.UserTables != 39 {
		t.Fatalf("UserTables = %d, want 39", c.UserTables)
	}
	if c.ForeignKeys != 131 {
		t.Fatalf("ForeignKeys = %d, want 131", c.ForeignKeys)
	}
	if c.IndexesTotal != 87 {
		t.Fatalf("IndexesTotal = %d, want 87", c.IndexesTotal)
	}
	if c.AutoIndexes != 49 {
		t.Fatalf("AutoIndexes = %d, want 49", c.AutoIndexes)
	}
	if c.ExplicitIndexes != 38 {
		t.Fatalf("ExplicitIndexes = %d, want 38", c.ExplicitIndexes)
	}
	if c.PartialUniqueIndexes != 11 {
		t.Fatalf("PartialUniqueIndexes = %d, want 11", c.PartialUniqueIndexes)
	}
	if c.Triggers != 10 {
		t.Fatalf("Triggers = %d, want 10", c.Triggers)
	}
	if c.JoinTriggers != 0 {
		t.Fatalf("JoinTriggers = %d, want 0", c.JoinTriggers)
	}
	if c.Views != 0 {
		t.Fatalf("Views = %d, want 0", c.Views)
	}
	if c.UserVersion != TargetUserVersion {
		t.Fatalf("UserVersion = %d, want %d", c.UserVersion, TargetUserVersion)
	}

	var family, rev, from string
	if err := st.Reader().QueryRow(`SELECT value FROM schema_meta WHERE key='schema_family'`).Scan(&family); err != nil {
		t.Fatalf("read schema_family: %v", err)
	}
	if err := st.Reader().QueryRow(`SELECT value FROM schema_meta WHERE key='schema_revision'`).Scan(&rev); err != nil {
		t.Fatalf("read schema_revision: %v", err)
	}
	if err := st.Reader().QueryRow(`SELECT value FROM schema_meta WHERE key='migrated_from'`).Scan(&from); err != nil {
		t.Fatalf("read migrated_from: %v", err)
	}
	if family != TargetSchemaFamily || rev != TargetSchemaRev || from != "fresh" {
		t.Fatalf("unexpected schema_meta: family=%q rev=%q from=%q", family, rev, from)
	}
}

func TestDDLContractActiveTurnUniqueness(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_turn.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','running',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("insert trn1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn2','p1','c1','th1','del2','wkp2','ses1','m_temp','tok2','starting',?,?)`,
		stamp, stamp); err == nil {
		t.Fatalf("expected duplicate active turn on same session/tuple to fail")
	}
	if _, err := st.Writer().ExecContext(ctx, `UPDATE turns SET state='succeeded', updated_at=? WHERE id='trn1'`, stamp); err != nil {
		t.Fatalf("settle trn1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn2','p1','c1','th1','del2','wkp2','ses1','m_temp','tok2','succeeded',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("sequential turn after settle should succeed, got %v", err)
	}
}

func TestDDLContractAssignmentHandoverPartialUnique(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_handover.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	for _, q := range []string{
		`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, created_at) VALUES('tsk1','p1','c1','Up Task','','Done','m_temp','open',1,'` + stamp + `')`,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn1','p1','c1','tsk1','m_temp','active','` + stamp + `')`,
	} {
		if _, err := st.Writer().ExecContext(ctx, q); err != nil {
			t.Fatalf("setup query failed: %v", err)
		}
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn_dup','p1','c1','tsk1','m_coord','active',?)`, stamp); err == nil {
		t.Fatalf("expected duplicate active assignment to fail")
	}
	for _, q := range []string{
		`UPDATE channel_members SET status='left' WHERE id='m_temp'`,
		`UPDATE assignments SET status='cancelled', ended_at='` + stamp + `' WHERE id='asn1'`,
		`UPDATE tasks SET status='handover_pending', assignee_member_id=NULL WHERE id='tsk1'`,
		`INSERT INTO decisions(id, project_id, channel_id, thread_id, task_id, assignment_id, kind, relay, recipient_id, source_message_id, version, question_json, author_member_id, author_turn_id, status, created_at) VALUES('dec_handover','p1','c1','th1','tsk1','asn1','handover','origin_thread','user','msg1',1,'{"question":"临时成员已退出，是否转交协调员？","recommended_member_id":"m_coord"}','m_temp',NULL,'open','` + stamp + `')`,
		`UPDATE tasks SET status='open', assignee_member_id='m_coord' WHERE id='tsk1'`,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn2','p1','c1','tsk1','m_coord','active','` + stamp + `')`,
	} {
		if _, err := st.Writer().ExecContext(ctx, q); err != nil {
			t.Fatalf("handover step (%s) failed: %v", q, err)
		}
	}
	var cnt int
	if err := st.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM assignments WHERE task_id='tsk1'`).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("assignments count = %d (err=%v), want 2", cnt, err)
	}
}

func TestDDLContractTaskCancelledAndMandateNoUnrevoke(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_mandate.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, status, revision, created_at) VALUES('tsk2','p1','c1','Down Task','','Verified','open',1,?)`, stamp); err != nil {
		t.Fatalf("insert tsk2 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO mandates(id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, policy_revision, objective, acceptance, status, created_at) VALUES('mnd1','p1','c1','th1','tsk2',1,'local-user-explicit/v1','Build report','Verified','active',?)`, stamp); err != nil {
		t.Fatalf("insert mnd1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`UPDATE mandates SET status='revoked', revoked_at=?, revoked_by='user', revoke_reason='Manual stop' WHERE id='mnd1'`, stamp); err != nil {
		t.Fatalf("revoke mnd1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx, `UPDATE mandates SET status='active', revoked_at=NULL WHERE id='mnd1'`); err == nil {
		t.Fatalf("expected unrevoke of mandate to be rejected by trigger")
	}
	if _, err := st.Writer().ExecContext(ctx, `DELETE FROM mandates WHERE id='mnd1'`); err == nil {
		t.Fatalf("expected delete of mandate to be rejected by trigger")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`UPDATE tasks SET status='cancelled', cancelled_at=?, cancel_reason='Mandate revoked' WHERE id='tsk2'`, stamp); err != nil {
		t.Fatalf("cancel tsk2 failed: %v", err)
	}
}

func TestDDLContractTaskThreadM2NAndPinnedArtifactRebind(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_m2n.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)

	if err := st.ExecWriteTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','succeeded','` + stamp + `','` + stamp + `')`,
			`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn2','p1','c1','th1','del2','wkp2','ses1','m_temp','tok2','succeeded','` + stamp + `','` + stamp + `')`,
			`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, created_at) VALUES('tsk1','p1','c1','Up Task','','Done','m_coord','open',2,'` + stamp + `')`,
			`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, status, revision, created_at) VALUES('tsk2','p1','c1','Down Task','','Use pinned artifact','open',1,'` + stamp + `')`,
			`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn2','p1','c1','tsk1','m_coord','active','` + stamp + `')`,
			`INSERT INTO task_thread_links(task_id, thread_id, project_id, channel_id, link_kind, created_at) VALUES('tsk1','th1','p1','c1','origin','` + stamp + `')`,
			`INSERT INTO task_thread_links(task_id, thread_id, project_id, channel_id, link_kind, created_at) VALUES('tsk1','th2','p1','c1','followup','` + stamp + `')`,
			`INSERT INTO task_thread_links(task_id, thread_id, project_id, channel_id, link_kind, created_at) VALUES('tsk2','th1','p1','c1','origin','` + stamp + `')`,
			`INSERT INTO attempts(id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, created_at, updated_at) VALUES('att1','p1','c1','tsk1',1,'asn2','m_coord','trn1','succeeded','` + stamp + `','` + stamp + `')`,
			`INSERT INTO attempts(id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, created_at, updated_at) VALUES('att2','p1','c1','tsk1',2,'asn2','m_coord','trn2','succeeded','` + stamp + `','` + stamp + `')`,
			`INSERT INTO submissions(id, project_id, channel_id, task_id, task_revision, attempt_id, summary, submitted_by, created_at) VALUES('sub1','p1','c1','tsk1',1,'att1','v1','m_coord','` + stamp + `')`,
			`INSERT INTO submissions(id, project_id, channel_id, task_id, task_revision, attempt_id, summary, submitted_by, created_at) VALUES('sub2','p1','c1','tsk1',2,'att2','v2 repaired','m_coord','` + stamp + `')`,
			`INSERT INTO artifacts(id, project_id, channel_id, name, current_version_id, created_at) VALUES('art1','p1','c1','report.md','ver2','` + stamp + `')`,
			`INSERT INTO artifact_versions(id, artifact_id, project_id, channel_id, source_task_id, author_id, blob_hash, size, applied, created_at) VALUES('ver1','art1','p1','c1','tsk1','m_coord','` + shaA + `',10,1,'` + stamp + `')`,
			`INSERT INTO artifact_versions(id, artifact_id, project_id, channel_id, source_task_id, author_id, blob_hash, size, expected_version_id, observed_version_id, applied, created_at) VALUES('ver2','art1','p1','c1','tsk1','m_coord','` + shaB + `',20,'ver1','ver1',1,'` + stamp + `')`,
			`INSERT INTO submission_artifacts(submission_id, artifact_id, version_id, project_id, channel_id) VALUES('sub1','art1','ver1','p1','c1')`,
			`INSERT INTO submission_artifacts(submission_id, artifact_id, version_id, project_id, channel_id) VALUES('sub2','art1','ver2','p1','c1')`,
			`INSERT INTO decisions(id, project_id, channel_id, thread_id, task_id, assignment_id, kind, relay, recipient_id, source_message_id, version, question_json, author_member_id, author_turn_id, status, created_at) VALUES('dec_rebind','p1','c1','th1','tsk2',NULL,'decision','origin_thread','user','msg1',1,'{"question":"是否切换至 ver2？"}','m_coord','trn2','open','` + stamp + `')`,
			`INSERT INTO task_dependencies(task_id, dependency_task_id, project_id, channel_id, ready_when, pinned_dependency_revision, pinned_submission_id, pinned_artifact_id, pinned_version_id, created_at) VALUES('tsk2','tsk1','p1','c1','accepted',1,'sub1','art1','ver1','` + stamp + `')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("m2n/pin fixture commit failed: %v", err)
	}

	if _, err := st.Writer().ExecContext(ctx,
		`UPDATE task_dependencies SET pinned_dependency_revision=2, pinned_submission_id='sub2', pinned_version_id='ver2', rebound_from_version_id='ver1', rebound_by='m_coord', rebound_at=? WHERE task_id='tsk2' AND dependency_task_id='tsk1'`,
		stamp); err == nil {
		t.Fatalf("expected non-user rebind_by to fail CHECK constraint")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`UPDATE task_dependencies SET pinned_dependency_revision=2, pinned_submission_id='sub2', pinned_version_id='ver2', rebound_from_version_id='ver1', rebound_by='user', rebound_at=?, rebind_decision_id='dec_rebind' WHERE task_id='tsk2' AND dependency_task_id='tsk1'`,
		stamp); err != nil {
		t.Fatalf("expected user-approved rebind to succeed, got %v", err)
	}
}

func TestDDLContractThreadHeadSkillPinRunExplanation(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_thread_skill.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()
	shaS := strings.Repeat("c", 64)

	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','running',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("insert trn1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at) VALUES('p1','c1','th1','',0,1,1,0,'constraint','Must support legacy CSV','src1','msg1',1,?)`,
		stamp); err != nil {
		t.Fatalf("insert head rev 1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at) VALUES('p1','c1','th1','',0,2,1,1,'plan','Second head must fail','src2','msg2',2,?)`,
		stamp); err == nil {
		t.Fatalf("expected second is_head=1 on same thread slot to fail")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO skill_snapshots(id, project_id, channel_id, name, source_kind, source_uri, content_sha256, created_at) VALUES('sk1','p1','c1','csv-audit','project_draft','skills/csv-audit/SKILL.md',?,?)`,
		shaS, stamp); err != nil {
		t.Fatalf("insert skill_snapshots failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO turn_skill_bindings(turn_id, skill_snapshot_id, loaded_at) VALUES('trn1','sk1',?)`, stamp); err != nil {
		t.Fatalf("insert turn_skill_bindings failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO run_explanations(turn_id, project_id, channel_id, thread_id, member_id, idempotency_key, text, created_at) VALUES('trn1','p1','c1','th1','m_temp','idem-expl-1','Checked CSV formula and confirmed scope.',?)`,
		stamp); err != nil {
		t.Fatalf("insert run_explanations failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx, `UPDATE run_explanations SET text='tampered' WHERE turn_id='trn1'`); err == nil {
		t.Fatalf("expected UPDATE on immutable run_explanations to be rejected by trigger")
	}
}

func TestDDLContractZeroMemberPresetDedup(t *testing.T) {
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_zeromember.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_policies(id, project_id, channel_id, thread_id, revision, is_current, tier, enabled, allow_zero_member_preset, allow_zero_member_create, preset_catalog_json, created_at) VALUES('pol_zm_1','p1','c1',NULL,1,1,'read_only_collab',1,1,1,'[{"id":"researcher","role":"researcher"}]',?)`,
		stamp); err != nil {
		t.Fatalf("insert channel_policies zero-member row failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre1','p1','c1','Researcher','researcher','temporary','active','preset','researcher','msg1',?)`,
		stamp); err != nil {
		t.Fatalf("first preset member join failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre2','p1','c1','Researcher 2','researcher','temporary','active','preset','researcher','msg2',?)`,
		stamp); err == nil {
		t.Fatalf("expected duplicate preset template join in same channel to fail")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt_dup_msg','p1','c1','Created Dup Msg','worker','temporary','active','create','custom-a','msg1',?)`,
		stamp); err == nil {
		t.Fatalf("expected duplicate origin_message_id in same channel to fail")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_bad_man','p1','c1','Bad Manual','worker','permanent','active','manual','researcher',NULL,?)`,
		stamp); err == nil {
		t.Fatalf("expected manual join_kind with non-empty preset_template_id to fail CHECK constraint")
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt1','p1','c1','Created 1','worker','temporary','active','create','custom-a','msg2',?)`,
		stamp); err != nil {
		t.Fatalf("create join_kind 1 failed: %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt2','p1','c1','Created 2','worker','temporary','active','create','custom-a','msg3',?)`,
		stamp); err != nil {
		t.Fatalf("create join_kind 2 with different origin_message_id should succeed, got %v", err)
	}
	if _, err := st.Writer().ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre_c2','p1','c2','Researcher C2','researcher','temporary','active','preset','researcher','msg_c2',?)`,
		stamp); err != nil {
		t.Fatalf("preset join in distinct channel c2 should succeed, got %v", err)
	}
}
