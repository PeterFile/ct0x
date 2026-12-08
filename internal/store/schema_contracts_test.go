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
		`INSERT INTO workspaces(id, name, is_default) VALUES('ws1','WS',0)`,
		`INSERT INTO agent_profiles(id, workspace_id, name, role, provider_id, created_at, updated_at) VALUES('researcher','ws1','Researcher','researcher','pi','` + stamp + `','` + stamp + `'),('preset-general-collaborator','ws1','Analyst','researcher','pi','` + stamp + `','` + stamp + `')`,
		`INSERT INTO projects(id, workspace_id, name, description, root_path, node_id, default_policy_tier, created_at) VALUES('p1','ws1','P1','','/tmp/p1',(SELECT id FROM execution_nodes WHERE is_default=1),'chat_only','` + stamp + `')`,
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
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			st.Close()
			t.Fatalf("seedContractFixture(%s) failed: %v", q, err)
		}
	}
	return st
}

func TestDDLContractActiveTurnUniqueness(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_turn.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','running',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("insert trn1 failed: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(10,'msg_th2','p1','c1','th2','user','local_user_chat','Th2','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_th2','p1','c1','th2','msg_th2','m_temp','queued','` + stamp + `')`,
		`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, state, created_at, updated_at) VALUES('wkp_th2','p1','c1','th2','del_th2','m_temp','pending','` + stamp + `','` + stamp + `')`,
		`INSERT INTO sessions(id, project_id, channel_id, thread_id, member_id, provider_id, native_session_id, purpose, created_at, updated_at) VALUES('ses2','p1','c1','th1','m_temp','pi','nat2','worker','` + stamp + `','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("setup split proof 1 (%s) failed: %v", q, err)
		}
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn_sess_dup','p1','c1','th2','del_th2','wkp_th2','ses1','m_temp','tok_s','starting',?,?)`,
		stamp, stamp); err == nil {
		t.Fatalf("expected idx_turns_active_session to reject second active turn on same session")
	} else if !strings.Contains(err.Error(), "turns.session_id") {
		t.Fatalf("expected error on turns.session_id, got %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn_thr_dup','p1','c1','th1','del2','wkp2','ses2','m_temp','tok_t','starting',?,?)`,
		stamp, stamp); err == nil {
		t.Fatalf("expected idx_turns_active_thread_member to reject second active turn on same thread+member")
	} else if !strings.Contains(err.Error(), "turns.project_id") {
		t.Fatalf("expected error on turns.(project_id,channel_id,thread_id,member_id), got %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE turns SET state='succeeded', updated_at=? WHERE id='trn1'`, stamp); err != nil {
		t.Fatalf("settle trn1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn2','p1','c1','th1','del2','wkp2','ses1','m_temp','tok2','succeeded',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("sequential turn after settle should succeed, got %v", err)
	}
}

func TestDDLContractAssignmentHandoverPartialUnique(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_handover.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	for _, q := range []string{
		`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, created_at) VALUES('tsk1','p1','c1','Up Task','','Done','m_temp','open',1,'` + stamp + `')`,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn1','p1','c1','tsk1','m_temp','active','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("setup query failed: %v", err)
		}
	}
	if _, err := st.writeDB.ExecContext(ctx,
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
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("handover step (%s) failed: %v", q, err)
		}
	}
	var cnt int
	if err := st.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM assignments WHERE task_id='tsk1'`).Scan(&cnt); err != nil || cnt != 2 {
		t.Fatalf("assignments count = %d (err=%v), want 2", cnt, err)
	}
}

func TestDDLContractTaskCancelledAndMandateNoUnrevoke(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_mandate.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	for _, q := range []string{
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','cancel_requested','` + stamp + `','` + stamp + `')`,
		`INSERT INTO tasks(id, project_id, channel_id, title, description, acceptance, assignee_member_id, status, revision, created_at) VALUES('tsk2','p1','c1','Down Task','','Verified','m_temp','open',1,'` + stamp + `')`,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, worker_member_id, status, created_at) VALUES('asn1','p1','c1','tsk2','m_temp','active','` + stamp + `')`,
		`INSERT INTO attempts(id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, created_at, updated_at) VALUES('att1','p1','c1','tsk2',1,'asn1','m_temp','trn1','cancel_requested','` + stamp + `','` + stamp + `')`,
		`INSERT INTO submissions(id, project_id, channel_id, task_id, task_revision, attempt_id, summary, submitted_by, created_at) VALUES('sub1','p1','c1','tsk2',1,'att1','Draft','m_temp','` + stamp + `')`,
		`UPDATE tasks SET active_attempt_id='att1', current_submission_id='sub1', status='submitted' WHERE id='tsk2'`,
		`UPDATE tasks SET status='handover_pending' WHERE id='tsk2'`,
		`INSERT INTO mandates(id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, authority_generation, policy_revision, objective, acceptance, status, created_at) VALUES('mnd1','p1','c1','th1','tsk2',1,1,'local-user-explicit/v1','Build report','Verified','active','` + stamp + `')`,
		`INSERT INTO mandates(id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, authority_generation, policy_revision, objective, acceptance, status, created_at) VALUES('mnd2','p1','c1','th1','tsk2',1,2,'local-user-explicit/v1','Build report v2','Verified','active','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("setup (%s) failed: %v", q, err)
		}
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE mandates SET authority_generation=99 WHERE id='mnd1'`); err == nil {
		t.Fatalf("expected mandate core mutation of authority_generation to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE mandates SET status='superseded' WHERE id='mnd2'`); err != nil {
		t.Fatalf("supersede mnd2 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE mandates SET status='active' WHERE id='mnd2'`); err == nil {
		t.Fatalf("expected un-supersede of mandate to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`UPDATE mandates SET status='revoked', revoked_at=?, revoked_by='user', revoke_reason='Manual stop' WHERE id='mnd1'`, stamp); err != nil {
		t.Fatalf("revoke mnd1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE mandates SET status='active', revoked_at=NULL WHERE id='mnd1'`); err == nil {
		t.Fatalf("expected unrevoke of mandate to be rejected by trigger")
	}
	if _, err := st.writeDB.ExecContext(ctx, `DELETE FROM mandates WHERE id='mnd1'`); err == nil {
		t.Fatalf("expected delete of mandate to be rejected by trigger")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`UPDATE tasks SET status='cancelled', cancelled_at=?, cancel_reason='Mandate revoked' WHERE id='tsk2'`, stamp); err != nil {
		t.Fatalf("cancel tsk2 retaining active_attempt_id failed: %v", err)
	}
}

func TestDDLContractTaskThreadM2NAndPinnedArtifactRebind(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_m2n.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()
	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)

	if err := fixtureTx(st, ctx, func(tx *sql.Tx) error {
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
			`INSERT INTO task_dependencies(task_id, dependency_task_id, project_id, channel_id, source_project_id, source_channel_id, ready_when, pinned_dependency_revision, pinned_submission_id, pinned_artifact_id, pinned_version_id, created_at) VALUES('tsk2','tsk1','p1','c1','p1','c1','accepted',1,'sub1','art1','ver1','` + stamp + `')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("m2n/pin fixture commit failed: %v", err)
	}

	t.Run("cross-channel pin", func(t *testing.T) {
		if _, err := st.writeDB.ExecContext(ctx,
			`INSERT INTO tasks(id,project_id,channel_id,title,acceptance,status,revision,created_at)
			VALUES('tsk_c2','p1','c2','Down Task','Use exact pin','open',1,?)`, stamp); err != nil {
			t.Fatal(err)
		}
		const insert = `INSERT INTO task_dependencies(task_id,dependency_task_id,project_id,channel_id,source_project_id,source_channel_id,
			cross_scope_authorized_by,pinned_dependency_revision,pinned_submission_id,pinned_artifact_id,pinned_version_id,created_at)
			VALUES('tsk_c2','tsk1','p1','c2','p1',?,?,1,'sub1','art1',?,?)`
		for _, invalid := range []struct {
			source, version string
			author          any
		}{
			{"c1", "ver1", nil},
			{"c1", "ver1", "agent"},
			{"c2", "ver1", "user"},
			{"c1", "ver2", "user"},
		} {
			if _, err := st.writeDB.ExecContext(ctx, insert, invalid.source, invalid.author, invalid.version, stamp); err == nil {
				t.Errorf("mismatched cross-channel pin was stored: %+v", invalid)
			}
		}
		if _, err := st.writeDB.ExecContext(ctx, insert, "c1", "user", "ver1", stamp); err != nil {
			t.Fatalf("exact authorized cross-channel pin was rejected: %v", err)
		}
	})

	if _, err := st.writeDB.ExecContext(ctx,
		`UPDATE task_dependencies SET pinned_dependency_revision=2, pinned_submission_id='sub2', pinned_version_id='ver2' WHERE task_id='tsk2' AND dependency_task_id='tsk1'`); err == nil {
		t.Fatal("pinned dependency changed without a human rebind")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`UPDATE task_dependencies SET pinned_dependency_revision=2, pinned_submission_id='sub2', pinned_version_id='ver2', rebound_from_version_id='ver1', rebound_by='m_coord', rebound_at=? WHERE task_id='tsk2' AND dependency_task_id='tsk1'`,
		stamp); err == nil {
		t.Fatalf("expected non-user rebind_by to fail CHECK constraint")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`UPDATE task_dependencies SET pinned_dependency_revision=2, pinned_submission_id='sub2', pinned_version_id='ver2', rebound_from_version_id='ver1', rebound_by='user', rebound_at=?, rebind_decision_id='dec_rebind' WHERE task_id='tsk2' AND dependency_task_id='tsk1'`,
		stamp); err != nil {
		t.Fatalf("expected user-approved rebind to succeed, got %v", err)
	}
}

func TestDDLContractThreadHeadSkillPinRunExplanation(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_thread_skill.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()
	shaS := strings.Repeat("c", 64)

	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn1','p1','c1','th1','del1','wkp1','ses1','m_temp','tok1','running',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("insert trn1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at) VALUES('p1','c1','th1','',0,1,1,0,'constraint','Must support legacy CSV','src1','msg1',1,?)`,
		stamp); err != nil {
		t.Fatalf("insert head rev 1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at) VALUES('p1','c1','th1','',0,2,1,0,'plan','Second head must fail','src2','msg2',2,?)`,
		stamp); err == nil {
		t.Fatalf("expected second is_head=1 on same thread slot to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO skill_snapshots(id, project_id, channel_id, name, source_kind, source_uri, content_sha256, created_at) VALUES('sk1','p1','c1','csv-audit','project_draft','skills/csv-audit/SKILL.md',?,?)`,
		shaS, stamp); err != nil {
		t.Fatalf("insert skill_snapshots failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turn_skill_bindings(turn_id, skill_snapshot_id, loaded_at) VALUES('trn1','sk1',?)`, stamp); err != nil {
		t.Fatalf("insert turn_skill_bindings failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO run_explanations(turn_id, project_id, channel_id, thread_id, member_id, idempotency_key, text, created_at) VALUES('trn1','p1','c1','th1','m_temp','idem-expl-1','Checked CSV formula and confirmed scope.',?)`,
		stamp); err != nil {
		t.Fatalf("insert run_explanations failed: %v", err)
	}
}

func TestDDLContractZeroMemberPresetDedup(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_zeromember.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_policies(id, project_id, channel_id, thread_id, revision, is_current, tier, enabled, allow_zero_member_preset, allow_zero_member_create, preferred_profile_id, created_at) VALUES('pol_zm_1','p1','c1',NULL,1,1,'read_only_collab',1,1,1,'researcher',?)`,
		stamp); err != nil {
		t.Fatalf("insert channel_policies zero-member row failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre1','p1','c1','Researcher','researcher','temporary','active','preset','researcher','msg1',?)`,
		stamp); err != nil {
		t.Fatalf("first preset member join failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre2','p1','c1','Researcher 2','researcher','temporary','active','preset','researcher','msg2',?)`,
		stamp); err == nil {
		t.Fatalf("expected duplicate preset template join in same channel to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt_dup_msg','p1','c1','Created Dup Msg','worker','temporary','active','create',NULL,'msg1',?)`,
		stamp); err == nil {
		t.Fatalf("expected duplicate origin_message_id in same channel to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_bad_man','p1','c1','Bad Manual','worker','permanent','active','manual','researcher',NULL,?)`,
		stamp); err == nil {
		t.Fatalf("expected manual join_kind with non-empty preset_template_id to fail CHECK constraint")
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt1','p1','c1','Created 1','worker','temporary','active','create',NULL,'msg2',?)`,
		stamp); err != nil {
		t.Fatalf("create join_kind 1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_crt2','p1','c1','Created 2','worker','temporary','active','create',NULL,'msg3',?)`,
		stamp); err != nil {
		t.Fatalf("create join_kind 2 with different origin_message_id should succeed, got %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, lifecycle, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_pre_c2','p1','c2','Researcher C2','researcher','temporary','active','preset','researcher','msg_c2',?)`,
		stamp); err != nil {
		t.Fatalf("preset join in distinct channel c2 should succeed, got %v", err)
	}
}

func TestDDLContractGroupADispatchIntentsAndPanelAllowPrep(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_group_a.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	// Zero-member channel c2 allows panel-authorized allow_preparation=1 without preauthorization_message_id.
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO channel_policies(id, project_id, channel_id, thread_id, revision, is_current, tier, enabled, allow_preparation, authorized_by, created_at) VALUES('pol_c2_panel','p1','c2',NULL,1,1,'read_only_collab',1,1,'user',?)`,
		stamp); err != nil {
		t.Fatalf("expected panel-authorized allow_preparation=1 without anchor message to succeed: %v", err)
	}

	// Group A: zero-member channel c2 message + pending dispatch intent in one transaction.
	if err := fixtureTx(st, ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, command_source_id, content, created_at) VALUES(10,'msg_c2_bg','p1','c2','th_c2','user','local_user_chat','src_c2_bg','Help inspect logs',?)`,
			stamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO channel_dispatch_intents(sequence, message_id, source_id, project_id, channel_id, thread_id, state, created_at) VALUES(10,'msg_c2_bg','src_c2_bg','p1','c2','th_c2','pending',?)`,
			stamp); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("Group A pending intent tx failed: %v", err)
	}

	for _, q := range []string{
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, provider_id, model, lifecycle, creator_id, owner_id, status, join_kind, preset_template_id, origin_message_id, created_at) VALUES('m_c2_pre','p1','c2','Analyst','researcher','pi','default','temporary','system','user','active','preset','preset-general-collaborator','msg_c2_bg','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(11,'msg_c2_notice','p1','c2','th_c2','platformnotice','platform','Joined preset','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_c2_bg','p1','c2','th_c2','msg_c2_bg','m_c2_pre','queued','` + stamp + `')`,
		`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, state, created_at, updated_at) VALUES('wkp_c2_bg','p1','c2','th_c2','del_c2_bg','m_c2_pre','pending','` + stamp + `','` + stamp + `')`,
		`UPDATE channel_dispatch_intents SET state='routed', delivery_id='del_c2_bg', recipient_member_id='m_c2_pre', route_kind='preset', join_notice_message_id='msg_c2_notice', completed_at='` + stamp + `' WHERE sequence=10`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("Group A settle step (%s) failed: %v", q, err)
		}
	}
}

func TestDDLContractGroupCThreadCorrectionsAndQueryPlans(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_group_c.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	for _, q := range []string{
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(10,'msg_corr_1','p1','c1','th1','user','local_user_policy','Move msg2 to th2','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(11,'msg_corr_2','p1','c1','th1','user','local_user_policy','Move msg2 back to th1','` + stamp + `')`,
		`INSERT INTO thread_state_revisions(project_id, channel_id, thread_id, task_id, task_revision, revision, is_head, slot, kind, content, source_id, source_message_id, source_sequence, confirmed_at, confirmed_at_correction_tip) VALUES('p1','c1','th1','',0,1,1,0,'constraint','Must preserve CSV','src_2','msg2',2,'` + stamp + `',0)`,
		`INSERT INTO thread_corrections(sequence, id, project_id, channel_id, command_message_id, target_message_id, original_thread_id, previous_thread_id, effective_thread_id, question, created_at) VALUES(1,'tcorr_1','p1','c1','msg_corr_1','msg2','th1','th1','th2','','` + stamp + `')`,
		`INSERT INTO thread_corrections(sequence, id, project_id, channel_id, command_message_id, target_message_id, original_thread_id, previous_thread_id, effective_thread_id, question, created_at) VALUES(2,'tcorr_2','p1','c1','msg_corr_2','msg2','th1','th2','th1','','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("Group C setup (%s) failed: %v", q, err)
		}
	}

	var movedLater int
	if err := st.readDB.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM thread_corrections c
			WHERE c.project_id='p1' AND c.channel_id='c1' AND c.target_message_id='msg2'
			  AND c.sequence > (SELECT confirmed_at_correction_tip FROM thread_state_revisions WHERE thread_id='th1' AND revision=1)
			  AND c.previous_thread_id <> c.effective_thread_id
		)`).Scan(&movedLater); err != nil || movedLater != 1 {
		t.Fatalf("expected round-trip A->B->A move after tip to be detected: moved=%d err=%v", movedLater, err)
	}

	var planLatest, planIncoming string
	if err := st.readDB.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT effective_thread_id FROM thread_corrections WHERE project_id='p1' AND channel_id='c1' AND target_message_id='msg2' AND previous_thread_id <> effective_thread_id ORDER BY sequence DESC LIMIT 1`).Scan(new(int), new(int), new(int), &planLatest); err != nil {
		t.Fatalf("EXPLAIN latest failed: %v", err)
	}
	if err := st.readDB.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT target_message_id FROM thread_corrections WHERE project_id='p1' AND channel_id='c1' AND effective_thread_id='th1' AND previous_thread_id <> effective_thread_id ORDER BY target_message_id, sequence`).Scan(new(int), new(int), new(int), &planIncoming); err != nil {
		t.Fatalf("EXPLAIN incoming failed: %v", err)
	}
	if !strings.Contains(planLatest, "idx_thread_corrections_latest") || !strings.Contains(planIncoming, "idx_thread_corrections_incoming") {
		t.Fatalf("expected correction indexes in query plan: latest=%q incoming=%q", planLatest, planIncoming)
	}
}

func TestDDLContractGroupBAndGroupDWorkReturn(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_group_bd.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	for _, q := range []string{
		`INSERT INTO channel_members(id, project_id, channel_id, name, role, provider_id, model, lifecycle, status, created_at) VALUES('m_sub','p1','c1','Sub','researcher','codex','default','temporary','active','` + stamp + `')`,
		`INSERT INTO sessions(id, project_id, channel_id, thread_id, member_id, provider_id, native_session_id, purpose, created_at, updated_at) VALUES('ses_sub','p1','c1','th1','m_sub','codex','nat_sub','worker','` + stamp + `','` + stamp + `')`,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn_owner','p1','c1','th1','del1','wkp1','ses1','m_temp','tok_o','running','` + stamp + `','` + stamp + `')`,
		`INSERT INTO tasks(id, project_id, channel_id, title, acceptance, assignee_member_id, status, revision, created_at) VALUES('tsk1','p1','c1','Investigate','Done','m_temp','open',1,'` + stamp + `')`,
		`INSERT INTO mandates(id, project_id, channel_id, thread_id, task_id, task_revision_at_admission, authority_generation, routing_decision_id, routing_kind, origin_trigger_id, policy_revision, objective, acceptance, assignee_member_id, status, created_at) VALUES('mnd1','p1','c1','th1','tsk1',1,1,'rd1','create_new','trg1','pol/v1','Investigate','Done','m_temp','active','` + stamp + `')`,
		`INSERT INTO assignments(id, project_id, channel_id, task_id, mandate_id, worker_member_id, status, created_at) VALUES('asn1','p1','c1','tsk1','mnd1','m_temp','active','` + stamp + `')`,
		`INSERT INTO attempts(id, project_id, channel_id, task_id, task_revision, assignment_id, actor_id, turn_id, state, created_at, updated_at) VALUES('att1','p1','c1','tsk1',1,'asn1','m_temp','trn_owner','running','` + stamp + `','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(20,'msg_inv','p1','c1','th1','m_coord','member','Discuss + delegate','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_inv','p1','c1','th1','msg_inv','m_temp','queued','` + stamp + `')`,
		`INSERT INTO channel_discussions(origin_message_id, project_id, channel_id, thread_id, root_inviter_id, max_invite_hops, max_targeted_wakes, created_at) VALUES('msg1','p1','c1','th1','m_coord',2,4,'` + stamp + `')`,
		`INSERT INTO channel_discussion_events(message_id, origin_message_id, project_id, channel_id, thread_id, step, source_message_id, kind, actor_id, recipient_id, delivery_id, related_invitation_id, expected_reply, message_json, created_at) VALUES('msg_inv','msg1','p1','c1','th1',1,'msg1','invite','m_coord','m_temp','del_inv',NULL,'investigate','{}','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(21,'msg_dlg','p1','c1','th1','m_temp','member','Delegate subwork','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_sub','p1','c1','th1','msg_dlg','m_sub','queued','` + stamp + `')`,
		`INSERT INTO wakeups(id, project_id, channel_id, thread_id, delivery_id, member_id, state, created_at, updated_at) VALUES('wkp_sub','p1','c1','th1','del_sub','m_sub','pending','` + stamp + `','` + stamp + `')`,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn_sub','p1','c1','th1','del_sub','wkp_sub','ses_sub','m_sub','tok_sub','running','` + stamp + `','` + stamp + `')`,
		`INSERT INTO task_work_delegations(id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, delegator_member_id, author_turn_id, author_attempt_id, member_id, question, allow_thread_messages, artifact_versions_json, max_delegations, ordinal, delivery_id, created_at) VALUES('dlg1','p1','c1','th1','tsk1',1,'asn1','mnd1',1,'m_temp','m_temp','trn_owner','att1','m_sub','Check table',0,'[]',4,1,'del_sub','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(22,'msg_rep','p1','c1','th1','m_sub','member','Done checking','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_rep','p1','c1','th1','msg_rep','m_temp','queued','` + stamp + `')`,
		`INSERT INTO task_work_reports(id, delegation_id, project_id, channel_id, thread_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at) VALUES('rep1','dlg1','p1','c1','th1','tsk1','m_sub','trn_sub','progress','Halfway',1,NULL,'` + stamp + `')`,
		`INSERT INTO task_work_reports(id, delegation_id, project_id, channel_id, thread_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at) VALUES('rep2','dlg1','p1','c1','th1','tsk1','m_sub','trn_sub','delivered','Complete',2,'del_rep','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(23,'msg_hb','p1','c1','th1','m_temp','platform','Handback notice','` + stamp + `')`,
		`INSERT INTO task_work_handbacks(id, project_id, channel_id, thread_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, coordinator_member_id, summary, notice_message_id, created_at) VALUES('hb1','p1','c1','th1','tsk1',1,'asn1','mnd1',1,'m_temp','trn_owner','att1','m_coord','Out of scope','msg_hb','` + stamp + `')`,
		`INSERT INTO messages(sequence, id, project_id, channel_id, thread_id, sender_id, source_kind, content, created_at) VALUES(24,'msg_wr','p1','c1','th1','m_temp','platform','Work return to root','` + stamp + `')`,
		`INSERT INTO deliveries(id, project_id, channel_id, thread_id, message_id, recipient_member_id, state, created_at) VALUES('del_wr','p1','c1','th1','msg_wr','m_coord','queued','` + stamp + `')`,
		`UPDATE channel_discussions SET work_return_invitation_message_id='msg_inv', work_return_handback_id='hb1', work_return_message_id='msg_wr', work_return_delivery_id='del_wr', work_returned_at='` + stamp + `' WHERE origin_message_id='msg1'`,
		`INSERT INTO task_work_inputs(id, source_id, source_message_id, project_id, channel_id, thread_id, task_id, task_revision, mandate_id, assignment_id, worker_member_id, before_revision, before_constraint, after_revision, after_constraint, content, status, created_at) VALUES('twi1','src_twi1','msg2','p1','c1','th1','tsk1',1,'mnd1','asn1','m_temp',0,'',1,'New constraint','New constraint','pending','` + stamp + `')`,
		`INSERT INTO task_constraint_impacts(id, input_id, project_id, channel_id, source_task_id, task_id, task_revision, kind, ref_id, created_at) VALUES('imp1','twi1','p1','c1','tsk1','tsk1',1,'stale_delegation','dlg1','` + stamp + `')`,
		`INSERT INTO task_constraint_impacts(id, input_id, project_id, channel_id, source_task_id, task_id, task_revision, kind, ref_id, created_at) VALUES('imp2','twi1','p1','c1','tsk1','tsk1',1,'stale_work_report','rep2','` + stamp + `')`,
	} {
		if _, err := st.writeDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("Group B/D step (%s) failed: %v", q, err)
		}
	}
}

func TestDDLContractMultiDirGrantsAndDecisionsCheck(t *testing.T) {
	t.Parallel()
	st := seedContractFixture(t, filepath.Join(t.TempDir(), "ddl_grants_dec.db"))
	defer st.Close()
	ctx := context.Background()
	stamp := nowUTC()

	// Multi-directory workspace_grants allowed for same member + scope; duplicate same directory rejected.
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO workspace_grants(id, project_id, channel_id, member_id, root, resolved_root, resource_key, scope, node_id, created_at) VALUES('wg1','p1','c1','m_temp','/tmp/d1','/tmp/d1','workspace:/tmp/d1','read_write',(SELECT node_id FROM projects WHERE id='p1'),?)`,
		stamp); err != nil {
		t.Fatalf("insert wg1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO workspace_grants(id, project_id, channel_id, member_id, root, resolved_root, resource_key, scope, node_id, created_at) VALUES('wg2','p1','c1','m_temp','/tmp/d2','/tmp/d2','workspace:/tmp/d2','read_write',(SELECT node_id FROM projects WHERE id='p1'),?)`,
		stamp); err != nil {
		t.Fatalf("multi-directory grant wg2 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO workspace_grants(id, project_id, channel_id, member_id, root, resolved_root, resource_key, scope, node_id, created_at) VALUES('wg_dup','p1','c1','m_temp','/tmp/d1','/tmp/d1','workspace:/tmp/d1','read_write',(SELECT node_id FROM projects WHERE id='p1'),?)`,
		stamp); err == nil {
		t.Fatalf("expected duplicate active grant on same directory+scope to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE workspace_grants SET scope='read_only' WHERE id='wg1'`); err == nil {
		t.Fatalf("expected core field mutation on workspace_grants to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE workspace_grants SET status='revoked', revoked_at=?, revoked_by='user' WHERE id='wg1'`, stamp); err != nil {
		t.Fatalf("revoke wg1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE workspace_grants SET status='active', revoked_at=NULL WHERE id='wg1'`); err == nil {
		t.Fatalf("expected unrevoke of workspace_grants to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `DELETE FROM workspace_grants WHERE id='wg1'`); err == nil {
		t.Fatalf("expected delete of workspace_grants to fail")
	}

	// Artifact read grants immutability and no-unrevoke.
	shaA := strings.Repeat("a", 64)
	if err := fixtureTx(st, ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO artifacts(id, project_id, channel_id, name, current_version_id, created_at) VALUES('art1','p1','c1','a.md','ver1','` + stamp + `')`,
			`INSERT INTO artifact_versions(id, artifact_id, project_id, channel_id, author_id, blob_hash, size, applied, created_at) VALUES('ver1','art1','p1','c1','m_temp','` + shaA + `',10,1,'` + stamp + `')`,
			`INSERT INTO artifact_read_grants(id, project_id, channel_id, thread_id, delivery_id, message_id, recipient_member_id, source_project_id, source_channel_id, artifact_id, version_id, created_at) VALUES('arg1','p1','c1','th1','del1','msg1','m_temp','p1','c1','art1','ver1','` + stamp + `')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("artifact_read_grants setup failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE artifact_read_grants SET version_id='ver2' WHERE id='arg1'`); err == nil {
		t.Fatalf("expected artifact_read_grants core tamper to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE artifact_read_grants SET status='revoked', revoked_at=? WHERE id='arg1'`, stamp); err != nil {
		t.Fatalf("revoke arg1 failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx, `UPDATE artifact_read_grants SET status='active', revoked_at=NULL WHERE id='arg1'`); err == nil {
		t.Fatalf("expected artifact_read_grants unrevoke to fail")
	}
	if _, err := st.writeDB.ExecContext(ctx, `DELETE FROM artifact_read_grants WHERE id='arg1'`); err == nil {
		t.Fatalf("expected artifact_read_grants delete to fail")
	}

	// Decisions status/answer consistency CHECK.
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO turns(id, project_id, channel_id, thread_id, delivery_id, wakeup_id, session_id, member_id, claim_token, state, created_at, updated_at) VALUES('trn_dec','p1','c1','th1','del1','wkp1','ses1','m_temp','tok_d','running',?,?)`,
		stamp, stamp); err != nil {
		t.Fatalf("insert trn_dec failed: %v", err)
	}
	if _, err := st.writeDB.ExecContext(ctx,
		`INSERT INTO decisions(id, project_id, channel_id, thread_id, kind, relay, recipient_id, source_message_id, version, question_json, version_history_json, author_member_id, author_turn_id, status, created_at) VALUES('dec_bad','p1','c1','th1','clarification','origin_thread','user','msg1',1,'{"question":"q"}','[]','m_temp','trn_dec','answered',?)`,
		stamp); err == nil {
		t.Fatalf("expected answered decision without answer_id/answered_at to fail CHECK")
	}
}

func TestDDLContractSkillAndPendingWakeupIndexes(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(targetSchemaSQL); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		table, index, query string
		args                []any
	}{
		{
			table: "skill_snapshots",
			index: "idx_skill_snapshots_name_scope_source",
			query: scopedSkillSelect + ` ORDER BY s.name DESC, s.id DESC LIMIT ?`,
			args:  []any{"p", "c", "p", "c", 51},
		},
		{
			table: "wakeups",
			index: "idx_wakeups_pending_attempt",
			query: wakeupSelect + ` WHERE project_id=? AND channel_id=? AND attempt_id=? AND state='pending'`,
			args:  []any{"p", "c", "a"},
		},
	} {
		t.Run(tc.index, func(t *testing.T) {
			var ddl string
			if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='index' AND tbl_name=? AND name=?`,
				tc.table, tc.index).Scan(&ddl); err != nil {
				t.Errorf("read index %s on %s from shipped DDL: %v", tc.index, tc.table, err)
			}

			rows, err := db.Query(`EXPLAIN QUERY PLAN `+tc.query, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var detail string
				if err := rows.Scan(new(int), new(int), new(int), &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(plan, "\n"), tc.index) {
				t.Errorf("plan %q does not use %s", plan, tc.index)
			}
			t.Logf("DDL = %q, plan = %q", ddl, plan)
		})
	}
}

func TestRepositoryHotLookupsUseScopedIndexes(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "indexed.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, tc := range []struct{ query, index string }{
		{`SELECT id FROM messages WHERE project_id='p' AND channel_id='c' AND sequence<100 ORDER BY sequence DESC LIMIT 50`, "idx_messages_channel_seq"},
		{`SELECT id FROM tasks WHERE project_id='p' AND channel_id='c' ORDER BY created_at DESC,id DESC LIMIT 50`, "idx_tasks_scope_created"},
		{`SELECT task_id FROM attempts WHERE turn_id='turn'`, "idx_attempts_turn"},
		{wakeupSelect + ` WHERE project_id='p' AND channel_id='c' AND attempt_id='a' AND state='pending'`, "idx_wakeups_pending_attempt"},
		{`SELECT message_id FROM channel_dispatch_intents WHERE state='pending' ORDER BY sequence LIMIT 50`, "idx_channel_dispatch_sequence_pending"},
	} {
		var detail string
		err := st.readDB.QueryRow(`EXPLAIN QUERY PLAN `+tc.query).Scan(new(int), new(int), new(int), &detail)
		if err != nil || !strings.Contains(detail, tc.index) {
			t.Fatalf("plan = %q, want index %s: %v", detail, tc.index, err)
		}
	}
}
