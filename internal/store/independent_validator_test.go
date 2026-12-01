package store

import (
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

func encodeV48MessagePayload(groupID, topicID, content, memberID string) string {
	var buf []byte
	for _, s := range []string{groupID, topicID, content, "explicit", memberID} {
		var l [8]byte
		binary.BigEndian.PutUint64(l[:], uint64(len(s)))
		buf = append(buf, l[:]...)
		buf = append(buf, s...)
	}
	return strings.ToUpper(hex.EncodeToString(buf))
}

// buildSyntheticMisalignedV48 builds a full v48 DB with:
// - independent misaligned policy revisions (coord 1..4 vs dispatch 1..2; default topic ” chat 1..2 vs disc 1..4; named topic 't1' chat 1..3 vs disc 1..2)
// - multi-version decision_request_versions (v1..v3) + decision_answers AND a clarification answered via decision_thread_answers
// - non-empty Group A (background bindings/intents/joins), Group B (delegations/reports/handbacks), Group C (thread_corrections A->B->A + thread_state_revisions), Group D (chat_discussions/events/work_returns)
func buildSyntheticMisalignedV48(t *testing.T, dbPath string) {
	t.Helper()
	buildEmptyV48DB(t, dbPath)
	db, err := openLegacyWritableSQLite(dbPath)
	if err != nil {
		t.Fatalf("openLegacyWritableSQLite failed: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY; PRAGMA temp_store = MEMORY; PRAGMA cache_size = -16000`); err != nil {
		t.Fatalf("set fixture pragmas failed: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin tx failed: %v", err)
	}
	defer tx.Rollback()

	ts := "2026-12-01T10:00:00.000000000Z"
	tsLater := "2026-12-01T10:05:00.000000000Z"
	clarPayloadHex := encodeV48MessagePayload("grp_syn", "t3", "Unclear request", "m_c2")
	clar2PayloadHex := encodeV48MessagePayload("grp_syn", "t4", "Asker will depart", "m_c1")
	cmds := []string{
		`INSERT INTO workspaces(id, name, is_default) VALUES('ws_syn', 'SynWS', 0)`,
		`INSERT INTO projects(id, workspace_id, name, description, created_at) VALUES('prj_syn', 'ws_syn', 'SynProj', '', '` + ts + `')`,
		`INSERT INTO project_directories(project_id, path, node_id) VALUES('prj_syn', '/tmp/syn', 'local')`,
		`INSERT INTO channels(id, project_id, legacy_group_id, name, description, created_at) VALUES('chn_syn', 'prj_syn', 'grp_syn', 'syn-chan', '', '` + ts + `')`,
		`INSERT INTO groups(id, name, description, created_at) VALUES('grp_syn', 'syn-chan', '', '` + ts + `')`,

		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_c1', 'grp_syn', 'Coord1', 'coordinator', 'pi', 'default', 'user', 'user', 'active', '', '` + ts + `')`,
		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_c2', 'grp_syn', 'Coord2', 'coordinator', 'pi', 'default', 'user', 'user', 'active', '', '` + ts + `')`,
		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_w1', 'grp_syn', 'Worker1', 'worker', 'pi', 'default', 'user', 'user', 'active', '', '` + ts + `')`,
		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_w2', 'grp_syn', 'Worker2', 'worker', 'codex', 'default', 'user', 'user', 'active', '', '` + ts + `')`,
		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_sub', 'grp_syn', 'Sub1', 'researcher', 'pi', 'default', 'user', 'user', 'active', '', '` + ts + `')`,
		`INSERT INTO members(id, group_id, name, role, provider_id, model, creator_id, owner_id, status, workspace, created_at) VALUES('m_pre', 'grp_syn', 'Preset1', 'researcher', 'pi', 'default', 'system', 'user', 'active', '', '` + ts + `')`,

		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_c2_t1', 'grp_syn', 'm_c2', 't1', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_c2_t3', 'grp_syn', 'm_c2', 't3', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_c1_t4', 'grp_syn', 'm_c1', 't4', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_w1_t1', 'grp_syn', 'm_w1', 't1', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_sub_t1', 'grp_syn', 'm_sub', 't1', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_c2_def', 'grp_syn', 'm_c2', '', '` + ts + `')`,
		`INSERT INTO conversations(id, group_id, member_id, topic_id, created_at) VALUES('conv_pre_def', 'grp_syn', 'm_pre', '', '` + ts + `')`,

		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_preauth_def', 'grp_syn', '', 'user', 'Enable prep on default', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_preauth_def2', 'grp_syn', '', 'user', 'Enable prep+ws on default', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_preauth_t1_r2', 'grp_syn', 't1', 'user', 'Enable inv on t1 r2', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_preauth_t1_r3', 'grp_syn', 't1', 'user', 'Enable ws on t1 r3', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_t1_start', 'grp_syn', 't1', 'user', 'Investigate t1', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_t2_anchor', 'grp_syn', 't2', 'user', 'Topic t2 anchor', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_bg_1', 'grp_syn', '', 'user', 'Zero member msg 1', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_bg_2', 'grp_syn', '', 'user', 'Zero member msg 2', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_bg_notice', 'grp_syn', '', 'platformnotice', 'Preset1 joined', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_t2_target', 'grp_syn', 't2', 'user', 'Target msg for correction', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_corr_1', 'grp_syn', '', 'user', 'Refers to t1', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_corr_2', 'grp_syn', '', 'user', 'Back to t2', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_disc_orig', 'grp_syn', 't1', 'user', 'Discuss and route', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_clar_orig', 'grp_syn', 't3', 'user', 'Unclear request', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_clar2_orig', 'grp_syn', 't4', 'user', 'Asker will depart', '` + ts + `')`,

		`INSERT INTO thread_routing_topics(group_id, topic_id, title, title_key, issue_id, origin_message_id) VALUES('grp_syn', 't1', 'Topic One', 'topic one', 'ISS-1', 'msg_t1_start')`,
		`INSERT INTO thread_routing_topics(group_id, topic_id, title, title_key, issue_id, origin_message_id) VALUES('grp_syn', 't2', 'Topic Two', 'topic two', 'ISS-2', 'msg_t2_anchor')`,

		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_pa_def', 'msg_preauth_def', 'local_user_policy', X'7B7D', 'ik_pa_def')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_pa_def2', 'msg_preauth_def2', 'local_user_policy', X'7B7D', 'ik_pa_def2')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_pa_t1_r2', 'msg_preauth_t1_r2', 'local_user_policy', X'7B7D', 'ik_pa_t1_r2')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_pa_t1_r3', 'msg_preauth_t1_r3', 'local_user_policy', X'7B7D', 'ik_pa_t1_r3')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_t1_start', 'msg_t1_start', 'local_user_chat', X'7B7D', 'ik_t1_start')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_bg_1', 'msg_bg_1', 'local_user_chat', X'7B7D', 'ik_bg_1')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_bg_2', 'msg_bg_2', 'local_user_chat', X'7B7D', 'ik_bg_2')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_t2_tgt', 'msg_t2_target', 'local_user_chat', X'7B7D', 'ik_t2_tgt')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_disc_orig', 'msg_disc_orig', 'local_user_chat', X'7B7D', 'ik_disc_orig')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_clar_orig', 'msg_clar_orig', 'local_user_chat', X'` + clarPayloadHex + `', 'ik_clar_orig')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key) VALUES('src_clar2_orig', 'msg_clar2_orig', 'local_user_chat', X'` + clar2PayloadHex + `', 'ik_clar2_orig')`,

		`INSERT INTO group_coordinator_binding_revisions(group_id, revision, member_id) VALUES('grp_syn', 1, 'm_c1'), ('grp_syn', 2, 'm_c2'), ('grp_syn', 3, 'm_c1'), ('grp_syn', 4, 'm_c2')`,
		`INSERT INTO group_coordinator_bindings(group_id, revision) VALUES('grp_syn', 1)`,
		`UPDATE group_coordinator_bindings SET revision = 2 WHERE group_id = 'grp_syn'`,
		`UPDATE group_coordinator_bindings SET revision = 3 WHERE group_id = 'grp_syn'`,
		`UPDATE group_coordinator_bindings SET revision = 4 WHERE group_id = 'grp_syn'`,
		`INSERT INTO group_dispatch_policy_revisions(group_id, revision, allowed_worker_ids) VALUES('grp_syn', 1, '["m_w1"]'), ('grp_syn', 2, '["m_w1","m_w2"]')`,
		`INSERT INTO group_dispatch_policies(group_id, revision) VALUES('grp_syn', 1)`,
		`UPDATE group_dispatch_policies SET revision = 2 WHERE group_id = 'grp_syn'`,

		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', '', 1, 1, 0, NULL, 'text_submission', 2, 'user')`,
		`INSERT INTO chat_policy_scopes(group_id, topic_id, revision, scope_kind, command_source_id) VALUES('grp_syn', '', 1, '', 'src_pa_def')`,
		`INSERT INTO chat_policies(group_id, topic_id, revision) VALUES('grp_syn', '', 1)`,
		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', '', 2, 1, 1, 'msg_preauth_def2', 'text_submission', 5, 'user')`,
		`INSERT INTO chat_policy_scopes(group_id, topic_id, revision, scope_kind, command_source_id) VALUES('grp_syn', '', 2, 'topic_summary', 'src_pa_def2')`,
		`INSERT INTO chat_workspace_policy_revisions(group_id, topic_id, revision, allow_workspace_changes) VALUES('grp_syn', '', 2, 1)`,
		`UPDATE chat_policies SET revision = 2 WHERE group_id = 'grp_syn' AND topic_id = ''`,
		`INSERT INTO chat_discussion_policy_revisions(group_id, topic_id, revision, max_invite_hops) VALUES('grp_syn', '', 1, 2), ('grp_syn', '', 2, 1), ('grp_syn', '', 3, 2), ('grp_syn', '', 4, 0)`,

		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', 't1', 1, 0, 0, NULL, 'text_submission', 1, 'user')`,
		`INSERT INTO chat_policies(group_id, topic_id, revision) VALUES('grp_syn', 't1', 1)`,
		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', 't1', 2, 1, 1, 'msg_preauth_t1_r2', 'text_submission', 3, 'user')`,
		`INSERT INTO chat_policy_scopes(group_id, topic_id, revision, scope_kind, command_source_id) VALUES('grp_syn', 't1', 2, 'topic_summary', 'src_pa_t1_r2')`,
		`INSERT INTO chat_investigation_policy_revisions(group_id, topic_id, revision, scope_json) VALUES('grp_syn', 't1', 2, '{"kind":"readonly"}')`,
		`UPDATE chat_policies SET revision = 2 WHERE group_id = 'grp_syn' AND topic_id = 't1'`,
		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', 't1', 3, 1, 1, 'msg_preauth_t1_r3', 'text_submission', 7, 'user')`,
		`INSERT INTO chat_policy_scopes(group_id, topic_id, revision, scope_kind, command_source_id) VALUES('grp_syn', 't1', 3, 'topic_summary', 'src_pa_t1_r3')`,
		`INSERT INTO chat_workspace_policy_revisions(group_id, topic_id, revision, allow_workspace_changes) VALUES('grp_syn', 't1', 3, 1)`,
		`UPDATE chat_policies SET revision = 3 WHERE group_id = 'grp_syn' AND topic_id = 't1'`,
		`INSERT INTO chat_discussion_policy_revisions(group_id, topic_id, revision, max_invite_hops) VALUES('grp_syn', 't1', 1, 1), ('grp_syn', 't1', 2, 0)`,

		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', 't3', 1, 1, 0, NULL, 'text_submission', 2, 'user')`,
		`INSERT INTO chat_policies(group_id, topic_id, revision) VALUES('grp_syn', 't3', 1)`,
		`INSERT INTO chat_policy_revisions(group_id, topic_id, revision, enabled, allow_preparation, preauthorization_message_id, action, max_admissions, authorized_by) VALUES('grp_syn', 't4', 1, 1, 0, NULL, 'text_submission', 2, 'user')`,
		`INSERT INTO chat_policies(group_id, topic_id, revision) VALUES('grp_syn', 't4', 1)`,

		`INSERT INTO thread_corrections(sequence, group_id, command_message_id, target_message_id, original_topic_id, previous_topic_id, effective_topic_id, question) VALUES(1, 'grp_syn', 'msg_corr_1', 'msg_t2_target', 't2', 't2', 't1', '')`,
		`INSERT INTO thread_corrections(sequence, group_id, command_message_id, target_message_id, original_topic_id, previous_topic_id, effective_topic_id, question) VALUES(2, 'grp_syn', 'msg_corr_2', 'msg_t2_target', 't2', 't1', 't2', '')`,
	}
	if _, err := tx.Exec(strings.Join(cmds, ";\n")); err != nil {
		t.Fatalf("synthetic setup failed: %v", err)
	}

	var seqT2Tgt, seqBg1, seqBg2, seqClar, seqClar2 int64
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_t2_target'`).Scan(&seqT2Tgt); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_bg_1'`).Scan(&seqBg1); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_bg_2'`).Scan(&seqBg2); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_clar_orig'`).Scan(&seqClar); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_clar2_orig'`).Scan(&seqClar2); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{
		`INSERT INTO thread_state_revisions(group_id, topic_id, task_id, task_revision, revision, slot, kind, content, source_id, source_position, confirmed_at, confirmed_at_correction_tip) VALUES('grp_syn', 't2', '', 0, 1, 0, 'constraint', 'Target msg for correction', 'src_t2_tgt', ` + fmt.Sprintf("%d", seqT2Tgt) + `, '` + ts + `', 0)`,
		`INSERT INTO group_background_bindings(group_id) VALUES('grp_syn')`,
		`INSERT INTO group_background_intents(sequence, message_id, source_id, group_id, topic_id) VALUES(` + fmt.Sprintf("%d", seqBg1) + `, 'msg_bg_1', 'src_bg_1', 'grp_syn', '')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_bg_1', 'msg_bg_1', 'grp_syn', '', 'conv_pre_def', 'm_pre', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO group_background_joins(member_id, group_id, topic_id, origin_message_id, notice_message_id, kind, template_id, provider_id, model) VALUES('m_pre', 'grp_syn', '', 'msg_bg_1', 'msg_bg_notice', 'preset', 'preset-general-collaborator', 'pi', 'default')`,
		`UPDATE group_background_intents SET delivery_id='del_bg_1', recipient_id='m_pre', route_kind='preset', completed_at='` + ts + `' WHERE sequence=` + fmt.Sprintf("%d", seqBg1),
		`INSERT INTO group_background_intents(sequence, message_id, source_id, group_id, topic_id) VALUES(` + fmt.Sprintf("%d", seqBg2) + `, 'msg_bg_2', 'src_bg_2', 'grp_syn', '')`,
	} {
		if _, err := tx.Exec(q); err != nil {
			t.Fatalf("synthetic Group A/C (%s): %v", q, err)
		}
	}

	var seqDiscOrig int64
	if err := tx.QueryRow(`SELECT sequence FROM message_log WHERE message_id='msg_disc_orig'`).Scan(&seqDiscOrig); err != nil {
		t.Fatal(err)
	}

	clarReceipt := fmt.Sprintf(
		`{"id":"ass_clar","candidate_id":"cand_clar","group_id":"grp_syn","topic_id":"t3","turn_id":"trn_c2_clar","assessed_by":"m_c2","message_id":"msg_clar_orig","source_id":"src_clar_orig","candidate_generation":%d,"policy_revision":1,"notice_message_id":"msg_clar_q","disposition":"clarify","outcome":"clarify","question":"Which CSV column?"}`,
		seqClar,
	)
	clar2Receipt := fmt.Sprintf(
		`{"id":"ass_clar2","candidate_id":"cand_clar2","group_id":"grp_syn","topic_id":"t4","turn_id":"trn_c1_clar2","assessed_by":"m_c1","message_id":"msg_clar2_orig","source_id":"src_clar2_orig","candidate_generation":%d,"policy_revision":1,"notice_message_id":"msg_clar2_q","disposition":"clarify","outcome":"clarify","question":"Confirm depart branch?"}`,
		seqClar2,
	)

	cmds2 := []string{
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_c2_disc', 'msg_disc_orig', 'grp_syn', 't1', 'conv_c2_t1', 'm_c2', 'accepted', 'trn_c2_disc', '', '` + ts + `')`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_c2_disc', 'conv_c2_t1', 'del_c2_disc', 'grp_syn', 'm_c2', 'tok_c2d', 'succeeded', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`INSERT INTO native_run_bindings(turn_id, conversation_id, group_id, member_id, purpose, binding_version, claim_digest) VALUES('trn_c2_disc', 'conv_c2_t1', 'grp_syn', 'm_c2', 'chat_intake/v1', 0, randomblob(32))`,
		`INSERT INTO chat_candidates(id, group_id, topic_id, message_id, member_id, turn_id, generation, policy_revision, binding_revision, dispatch_policy_revision) VALUES('cand_disc', 'grp_syn', 't1', 'msg_disc_orig', 'm_c2', 'trn_c2_disc', ` + fmt.Sprintf("%d", seqDiscOrig) + `, 3, 4, 2)`,
		`INSERT INTO chat_intake_executions(candidate_id, turn_id, purpose, claim_digest, source_id, source_kind) SELECT 'cand_disc', 'trn_c2_disc', 'chat_intake/v1', claim_digest, 'src_disc_orig', 'local_user_chat' FROM native_run_bindings WHERE turn_id='trn_c2_disc'`,
		`INSERT INTO chat_assessments(id, candidate_id, payload, receipt_json) VALUES('ass_disc', 'cand_disc', X'7B7D', '{}')`,

		// Clarification answered via decision_thread_answers on topic t3
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_c2_clar', 'msg_clar_orig', 'grp_syn', 't3', 'conv_c2_t3', 'm_c2', 'accepted', 'trn_c2_clar', '', '` + ts + `')`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_c2_clar', 'conv_c2_t3', 'del_c2_clar', 'grp_syn', 'm_c2', 'tok_c2cl', 'succeeded', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`INSERT INTO native_run_bindings(turn_id, conversation_id, group_id, member_id, purpose, binding_version, claim_digest) VALUES('trn_c2_clar', 'conv_c2_t3', 'grp_syn', 'm_c2', 'chat_intake/v1', 0, randomblob(32))`,
		`INSERT INTO chat_candidates(id, group_id, topic_id, message_id, member_id, turn_id, generation, policy_revision, binding_revision, dispatch_policy_revision) VALUES('cand_clar', 'grp_syn', 't3', 'msg_clar_orig', 'm_c2', 'trn_c2_clar', ` + fmt.Sprintf("%d", seqClar) + `, 1, 4, 2)`,
		`INSERT INTO chat_intake_executions(candidate_id, turn_id, purpose, claim_digest, source_id, source_kind) SELECT 'cand_clar', 'trn_c2_clar', 'chat_intake/v1', claim_digest, 'src_clar_orig', 'local_user_chat' FROM native_run_bindings WHERE turn_id='trn_c2_clar'`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_clar_q', 'grp_syn', 't3', 'm_c2', 'Which CSV column?', '` + ts + `')`,
		`INSERT INTO chat_assessments(id, candidate_id, notice_message_id, payload, receipt_json) VALUES('ass_clar', 'cand_clar', 'msg_clar_q', X'7B7D', '` + clarReceipt + `')`,
		`INSERT INTO decision_requests(id, group_id, topic_id, recipient_id, kind, relay, chat_source_id, chat_assessment_id, source_message_id, source_sequence, created_at) VALUES('dec_clar', 'grp_syn', 't3', 'user', 'clarification', 'origin_thread', 'src_clar_orig', 'ass_clar', 'msg_clar_orig', ` + fmt.Sprintf("%d", seqClar) + `, '` + ts + `')`,
		`INSERT INTO decision_request_versions(request_id, version, question_json, author_member_id, author_turn_id, created_at) VALUES('dec_clar', 1, '{"question":"Which CSV column?","choices":["col_a","col_b"]}', 'm_c2', 'trn_c2_clar', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('thread-decision-answer:msg_1', 'grp_syn', 't3', 'user', 'col_a', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('thread-decision-answer:del_1', 'thread-decision-answer:msg_1', 'grp_syn', 't3', 'conv_c2_t3', 'm_c2', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO decision_thread_answers(id, request_id, version, option_index, reply_message_id, delivery_id, created_at) VALUES('thread-decision-answer:ans_1', 'dec_clar', 1, 1, 'thread-decision-answer:msg_1', 'thread-decision-answer:del_1', '` + ts + `')`,

		// Answered clarification whose asker subsequently leaves (trigger sets withdrawn_at despite answer row)
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_c1_clar2', 'msg_clar2_orig', 'grp_syn', 't4', 'conv_c1_t4', 'm_c1', 'accepted', 'trn_c1_clar2', '', '` + ts + `')`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_c1_clar2', 'conv_c1_t4', 'del_c1_clar2', 'grp_syn', 'm_c1', 'tok_c1cl2', 'succeeded', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`INSERT INTO native_run_bindings(turn_id, conversation_id, group_id, member_id, purpose, binding_version, claim_digest) VALUES('trn_c1_clar2', 'conv_c1_t4', 'grp_syn', 'm_c1', 'chat_intake/v1', 0, randomblob(32))`,
		`INSERT INTO chat_candidates(id, group_id, topic_id, message_id, member_id, turn_id, generation, policy_revision, binding_revision, dispatch_policy_revision) VALUES('cand_clar2', 'grp_syn', 't4', 'msg_clar2_orig', 'm_c1', 'trn_c1_clar2', ` + fmt.Sprintf("%d", seqClar2) + `, 1, 4, 2)`,
		`INSERT INTO chat_intake_executions(candidate_id, turn_id, purpose, claim_digest, source_id, source_kind) SELECT 'cand_clar2', 'trn_c1_clar2', 'chat_intake/v1', claim_digest, 'src_clar2_orig', 'local_user_chat' FROM native_run_bindings WHERE turn_id='trn_c1_clar2'`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_clar2_q', 'grp_syn', 't4', 'm_c1', 'Confirm depart branch?', '` + ts + `')`,
		`INSERT INTO chat_assessments(id, candidate_id, notice_message_id, payload, receipt_json) VALUES('ass_clar2', 'cand_clar2', 'msg_clar2_q', X'7B7D', '` + clar2Receipt + `')`,
		`INSERT INTO decision_requests(id, group_id, topic_id, recipient_id, kind, relay, chat_source_id, chat_assessment_id, source_message_id, source_sequence, created_at) VALUES('dec_clar_departed', 'grp_syn', 't4', 'user', 'clarification', 'origin_thread', 'src_clar2_orig', 'ass_clar2', 'msg_clar2_orig', ` + fmt.Sprintf("%d", seqClar2) + `, '` + ts + `')`,
		`INSERT INTO decision_request_versions(request_id, version, question_json, author_member_id, author_turn_id, created_at) VALUES('dec_clar_departed', 1, '{"question":"Confirm depart branch?","choices":["yes","no"]}', 'm_c1', 'trn_c1_clar2', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('thread-decision-answer:msg_left', 'grp_syn', 't4', 'user', 'yes', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('thread-decision-answer:del_left', 'thread-decision-answer:msg_left', 'grp_syn', 't4', 'conv_c1_t4', 'm_c1', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO decision_thread_answers(id, request_id, version, option_index, reply_message_id, delivery_id, created_at) VALUES('thread-decision-answer:ans_left', 'dec_clar_departed', 1, 1, 'thread-decision-answer:msg_left', 'thread-decision-answer:del_left', '` + ts + `')`,

		`INSERT INTO chat_discussions(origin_message_id, group_id, topic_id, root_inviter_id, max_invite_hops, max_targeted_wakes) VALUES('msg_disc_orig', 'grp_syn', 't1', 'm_c2', 2, 4)`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_disc_inv', 'grp_syn', 't1', 'm_c2', 'm_w1 please take over', '` + ts + `')`,
		`INSERT INTO message_command_sources(id, message_id, kind, payload, idempotency_key, turn_id, claim_digest) SELECT 'src_disc_inv', 'msg_disc_inv', 'member', X'7B7D', 'ik_disc_inv', 'trn_c2_disc', claim_digest FROM chat_intake_executions WHERE turn_id='trn_c2_disc'`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_disc_inv', 'msg_disc_inv', 'grp_syn', 't1', 'conv_w1_t1', 'm_w1', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO chat_discussion_events(message_id, origin_message_id, group_id, topic_id, step, source_message_id, candidate_id, kind, actor_id, recipient_id, delivery_id, related_invitation_id, expected_reply, message_json) VALUES('msg_disc_inv', 'msg_disc_orig', 'grp_syn', 't1', 1, 'msg_disc_orig', 'cand_disc', 'invite', 'm_c2', 'm_w1', 'del_disc_inv', NULL, 'report', '{}')`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_w1_disc', 'conv_w1_t1', 'del_disc_inv', 'grp_syn', 'm_w1', 'tok_w1d', 'succeeded', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`UPDATE deliveries SET state='accepted', turn_id='trn_w1_disc' WHERE id='del_disc_inv'`,
		`INSERT INTO native_run_bindings(turn_id, conversation_id, group_id, member_id, purpose, binding_version, claim_digest) VALUES('trn_w1_disc', 'conv_w1_t1', 'grp_syn', 'm_w1', 'chat_intake/v1', 0, randomblob(32))`,
		`INSERT INTO chat_candidates(id, group_id, topic_id, message_id, member_id, turn_id, generation, policy_revision, binding_revision, dispatch_policy_revision) VALUES('cand_admit', 'grp_syn', 't1', 'msg_disc_inv', 'm_w1', 'trn_w1_disc', (SELECT sequence FROM message_log WHERE message_id='msg_disc_inv'), 3, 4, 2)`,
		`INSERT INTO chat_intake_executions(candidate_id, turn_id, purpose, claim_digest, source_id, source_kind) SELECT 'cand_admit', 'trn_w1_disc', 'chat_intake/v1', claim_digest, 'src_disc_inv', 'member' FROM native_run_bindings WHERE turn_id='trn_w1_disc'`,

		`INSERT INTO coordination_triggers(id, source_kind, group_id, topic_id, message_id, message_sequence, created_at) VALUES('trg_syn', 'local_im', 'grp_syn', 't1', 'msg_disc_inv', (SELECT sequence FROM message_log WHERE message_id='msg_disc_inv'), '` + ts + `')`,
		`INSERT INTO tasks(id, group_id, title, description, acceptance, assignee_id, status, revision, created_at) VALUES('tsk_syn', 'grp_syn', 'SynTask', '', 'Done', 'm_w1', 'open', 1, '` + ts + `')`,
		`INSERT INTO routing_decisions(id, trigger_id, group_id, topic_id, kind, actor_id, policy_revision, reason, task_id, task_revision_at_admission, mandate_id, created_at) VALUES('rd_syn', 'trg_syn', 'grp_syn', 't1', 'create_new', 'user', 'local-user-explicit/v1', 'chat admitted', 'tsk_syn', 1, 'mnd_syn', '` + ts + `')`,
		`INSERT INTO mandates(id, decision_id, origin_trigger_id, group_id, topic_id, task_id, task_revision_at_admission, authority_kind, authorized_by, strength, policy_revision, objective, description, acceptance, assignee_id, dependency_ids, created_at) VALUES('mnd_syn', 'rd_syn', 'trg_syn', 'grp_syn', 't1', 'tsk_syn', 1, 'local_user_explicit', 'user', 'explicit', 'local-user-explicit/v1', 'SynTask', '', 'Done', 'm_w1', '[]', '` + ts + `')`,
		`INSERT INTO task_coordination(task_id, group_id, topic_id, current_mandate_id, authority_generation) VALUES('tsk_syn', 'grp_syn', 't1', 'mnd_syn', 1)`,
		`INSERT INTO coordination_dispatch_requests(id, group_id, topic_id, task_id, task_revision, authority_generation, mandate_id, coordinator_member_id, binding_revision, policy_revision, requested_by, reason, created_at) VALUES('req_syn', 'grp_syn', 't1', 'tsk_syn', 1, 1, 'mnd_syn', 'm_c2', 4, 2, 'user', 'admitted', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_req_coord', 'grp_syn', 't1', 'user', 'Dispatch request notice', '` + ts + `')`,
		`INSERT INTO chat_assessments(id, candidate_id, decision_id, dispatch_request_id, notice_message_id, payload, receipt_json) VALUES('ass_admit', 'cand_admit', 'rd_syn', 'req_syn', 'msg_req_coord', X'7B7D', '{}')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_req_coord', 'msg_req_coord', 'grp_syn', 't1', 'conv_c2_t1', 'm_c2', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO coordination_dispatch_state(request_id, task_id, group_id, generation, status, attempt_count, next_attempt_at, updated_at, last_error_code, held_reason, message_id, delivery_id, conversation_id, delivered_member_id, materialized_from_generation, materialized_at, decision_id) VALUES('req_syn', 'tsk_syn', 'grp_syn', 1, 'pending', 0, '` + ts + `', '` + ts + `', '', '', NULL, NULL, NULL, NULL, NULL, NULL, NULL)`,
		`UPDATE coordination_dispatch_state SET generation=2, status='enqueued', message_id='msg_req_coord', delivery_id='del_req_coord', conversation_id='conv_c2_t1', delivered_member_id='m_c2', materialized_from_generation=1, materialized_at='` + ts + `' WHERE request_id='req_syn'`,
		`UPDATE deliveries SET state='accepted', turn_id='trn_c2_coord' WHERE id='del_req_coord'`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_c2_coord', 'conv_c2_t1', 'del_req_coord', 'grp_syn', 'm_c2', 'tok_c2c', 'running', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`INSERT INTO coordination_decisions(id, request_id, task_id, group_id, coordinator_member_id, coordinator_turn_id, kind, worker_member_id, assignment_id, reason, created_at) VALUES('cdec_syn', 'req_syn', 'tsk_syn', 'grp_syn', 'm_c2', 'trn_c2_coord', 'assign', 'm_w1', 'asn_syn', 'fit', '` + ts + `')`,
		`INSERT INTO coordination_assignments(id, request_id, decision_id, task_id, group_id, worker_member_id, created_at) VALUES('asn_syn', 'req_syn', 'cdec_syn', 'tsk_syn', 'grp_syn', 'm_w1', '` + ts + `')`,
		`INSERT INTO coordination_assignment_dispatch(assignment_id, task_id, group_id, worker_member_id, generation, status, attempt_count, next_attempt_at, updated_at, last_error_code, held_reason, message_id, delivery_id, conversation_id, delivered_member_id, materialized_from_generation, materialized_at) VALUES('asn_syn', 'tsk_syn', 'grp_syn', 'm_w1', 1, 'pending', 0, '` + ts + `', '` + ts + `', '', '', NULL, NULL, NULL, NULL, NULL, NULL)`,
		`UPDATE coordination_dispatch_state SET generation=3, status='assigned', updated_at='` + ts + `', decision_id='cdec_syn' WHERE request_id='req_syn'`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_asg_w1', 'grp_syn', 't1', 'm_c2', 'Assigned SynTask to m_w1', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_asg_w1', 'msg_asg_w1', 'grp_syn', 't1', 'conv_w1_t1', 'm_w1', 'queued', '', '', '` + ts + `')`,
		`UPDATE coordination_assignment_dispatch SET generation=2, status='enqueued', message_id='msg_asg_w1', delivery_id='del_asg_w1', conversation_id='conv_w1_t1', delivered_member_id='m_w1', materialized_from_generation=1, materialized_at='` + ts + `' WHERE assignment_id='asn_syn'`,
		`UPDATE deliveries SET state='accepted', turn_id='trn_w1_work' WHERE id='del_asg_w1'`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_w1_work', 'conv_w1_t1', 'del_asg_w1', 'grp_syn', 'm_w1', 'tok_w1w', 'running', '', '` + ts + `', '` + ts + `', '` + ts + `')`,
		`INSERT INTO task_attempts(id, task_id, group_id, task_revision, actor_id, turn_id, created_at) VALUES('att_syn', 'tsk_syn', 'grp_syn', 1, 'm_w1', 'trn_w1_work', '` + ts + `')`,
		`UPDATE tasks SET active_attempt_id='att_syn' WHERE id='tsk_syn'`,
		`INSERT INTO coordination_assignment_attempts(assignment_id, group_id, task_id, worker_member_id, turn_id, attempt_id, task_revision, created_at) VALUES('asn_syn', 'grp_syn', 'tsk_syn', 'm_w1', 'trn_w1_work', 'att_syn', 1, '` + ts + `')`,

		`INSERT INTO decision_requests(id, group_id, topic_id, recipient_id, kind, relay, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, origin_trigger_id, source_message_id, source_sequence, created_at) VALUES('dec_multi', 'grp_syn', 't1', 'user', 'decision', 'task_owner', 'tsk_syn', 1, 'asn_syn', 'mnd_syn', 1, 'm_w1', 'trg_syn', 'msg_disc_inv', (SELECT sequence FROM message_log WHERE message_id='msg_disc_inv'), '` + ts + `')`,
		`INSERT INTO decision_request_versions(request_id, version, question_json, author_member_id, author_turn_id, author_attempt_id, created_at) VALUES('dec_multi', 1, '{"question":"V1 question","choices":["Approve option 1","Reject"]}', 'm_w1', 'trn_w1_work', 'att_syn', '` + ts + `')`,
		`INSERT INTO decision_request_versions(request_id, version, question_json, author_member_id, author_turn_id, author_attempt_id, created_at) VALUES('dec_multi', 2, '{"question":"V2 question","choices":["Approve option 1","Reject"]}', 'm_w1', 'trn_w1_work', 'att_syn', '` + ts + `')`,
		`INSERT INTO decision_request_versions(request_id, version, question_json, author_member_id, author_turn_id, author_attempt_id, created_at, expires_at) VALUES('dec_multi', 3, '{"question":"V3 final question","choices":["Approve option 1","Reject"]}', 'm_w1', 'trn_w1_work', 'att_syn', '` + ts + `', '` + tsLater + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_dec_ans', 'grp_syn', 't1', 'user', 'Approve option 1', '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_dec_wake', 'grp_syn', 't1', 'm_c2', 'Wake owner with decision answer', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_dec_wake', 'msg_dec_wake', 'grp_syn', 't1', 'conv_w1_t1', 'm_w1', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO decision_answers(id, request_id, version, actor_id, text, option_index, reply_message_id, wake_delivery_id, created_at) VALUES('decision-answer:syn1', 'dec_multi', 3, 'user', 'Approve option 1', 1, 'msg_dec_ans', 'del_dec_wake', '` + ts + `')`,
		`INSERT INTO task_work_deliveries(delivery_id, source_kind, source_id, assignment_id, task_id, task_revision, mandate_id, authority_generation, owner_member_id, member_id, sender_member_id, group_id, topic_id, conversation_id, message_id) VALUES('del_dec_wake', 'followup', 'decision-answer:syn1', 'asn_syn', 'tsk_syn', 1, 'mnd_syn', 1, 'm_w1', 'm_w1', 'm_c2', 'grp_syn', 't1', 'conv_w1_t1', 'msg_dec_wake')`,

		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_dlg_1', 'grp_syn', 't1', 'm_w1', 'Please analyze CSV', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_dlg_1', 'msg_dlg_1', 'grp_syn', 't1', 'conv_sub_t1', 'm_sub', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO task_work_delegations(id, group_id, topic_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, member_id, question, allow_topic_messages, artifact_versions, max_delegations, ordinal, delivery_id, created_at) VALUES('dlg_syn', 'grp_syn', 't1', 'tsk_syn', 1, 'asn_syn', 'mnd_syn', 1, 'm_w1', 'trn_w1_work', 'att_syn', 'm_sub', 'Check CSV edge cases', 0, '[]', 4, 1, 'del_dlg_1', '` + ts + `')`,
		`INSERT INTO task_work_deliveries(delivery_id, source_kind, source_id, assignment_id, task_id, task_revision, mandate_id, authority_generation, owner_member_id, member_id, sender_member_id, group_id, topic_id, conversation_id, message_id) VALUES('del_dlg_1', 'delegation', 'dlg_syn', 'asn_syn', 'tsk_syn', 1, 'mnd_syn', 1, 'm_w1', 'm_sub', 'm_w1', 'grp_syn', 't1', 'conv_sub_t1', 'msg_dlg_1')`,
		`UPDATE deliveries SET state='accepted', turn_id='trn_sub_1' WHERE id='del_dlg_1'`,
		`INSERT INTO turns(id, conversation_id, delivery_id, group_id, member_id, claim_token, state, native_session_id, accepted_at, created_at, updated_at) VALUES('trn_sub_1', 'conv_sub_t1', 'del_dlg_1', 'grp_syn', 'm_sub', 'tok_sub1', 'running', '', '` + ts + `', '` + ts + `', '` + ts + `')`,

		`INSERT INTO task_work_reports(id, delegation_id, group_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at) VALUES('rep_syn_1', 'dlg_syn', 'grp_syn', 'tsk_syn', 'm_sub', 'trn_sub_1', 'progress', '50% scanned', 1, NULL, '` + ts + `')`,
		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_rep_2', 'grp_syn', 't1', 'm_sub', 'Report delivered', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_rep_2', 'msg_rep_2', 'grp_syn', 't1', 'conv_w1_t1', 'm_w1', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO task_work_reports(id, delegation_id, group_id, task_id, worker_member_id, source_turn_id, kind, summary, ordinal, delivery_id, created_at) VALUES('rep_syn_2', 'dlg_syn', 'grp_syn', 'tsk_syn', 'm_sub', 'trn_sub_1', 'delivered', 'Found 0 anomalies', 2, 'del_rep_2', '` + ts + `')`,
		`INSERT INTO task_work_deliveries(delivery_id, source_kind, source_id, assignment_id, task_id, task_revision, mandate_id, authority_generation, owner_member_id, member_id, sender_member_id, group_id, topic_id, conversation_id, message_id) VALUES('del_rep_2', 'report', 'rep_syn_2', 'asn_syn', 'tsk_syn', 1, 'mnd_syn', 1, 'm_w1', 'm_w1', 'm_sub', 'grp_syn', 't1', 'conv_w1_t1', 'msg_rep_2')`,

		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_hb_notice', 'grp_syn', 't1', 'm_w1', 'Handing back task', '` + ts + `')`,
		`INSERT INTO task_work_handbacks(id, group_id, topic_id, task_id, task_revision, assignment_id, mandate_id, authority_generation, owner_member_id, author_turn_id, author_attempt_id, coordinator_member_id, summary, notice_message_id, created_at) VALUES('hb_syn', 'grp_syn', 't1', 'tsk_syn', 1, 'asn_syn', 'mnd_syn', 1, 'm_w1', 'trn_w1_work', 'att_syn', 'm_c2', 'Handing back after sub-report', 'msg_hb_notice', '` + ts + `')`,

		`INSERT INTO messages(id, group_id, topic_id, sender_id, content, created_at) VALUES('msg_wr_syn', 'grp_syn', 't1', 'm_w1', 'Work return summary to root inviter', '` + ts + `')`,
		`INSERT INTO deliveries(id, message_id, group_id, topic_id, conversation_id, recipient_id, state, turn_id, error, created_at) VALUES('del_wr_syn', 'msg_wr_syn', 'grp_syn', 't1', 'conv_c2_t1', 'm_c2', 'queued', '', '', '` + ts + `')`,
		`INSERT INTO chat_discussion_work_returns(origin_message_id, group_id, topic_id, invitation_message_id, handback_id, message_id, delivery_id) VALUES('msg_disc_orig', 'grp_syn', 't1', 'msg_disc_inv', 'hb_syn', 'msg_wr_syn', 'del_wr_syn')`,
		`UPDATE members SET status='left' WHERE id='m_c1'`,
	}
	if _, err := tx.Exec(strings.Join(cmds2, ";\n")); err != nil {
		t.Fatalf("synthetic complex setup failed: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// verifyLosslessIndependent never calls ExtractV48Snapshot/ExtractTargetSnapshot/extractFromV48;
// it independently queries source v48 and target_v1 SQLite databases.
func verifyLosslessIndependent(t *testing.T, srcV48Path, dstTargetPath string) {
	t.Helper()
	src, err := openReadOnlySQLite(srcV48Path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := openReadOnlySQLite(dstTargetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	ic, fkViolations, err := CheckIntegrityAndFK(dst)
	if err != nil || ic != "ok" || fkViolations != 0 {
		t.Fatalf("target integrity=%q fk=%d err=%v", ic, fkViolations, err)
	}
	counts, err := InspectSchemaCounts(dst)
	if err != nil {
		t.Fatalf("InspectSchemaCounts failed: %v", err)
	}
	if err := counts.ValidateTargetV1(); err != nil {
		t.Fatalf("target schema counts validation failed: %v", err)
	}

	countPairs := [][2]string{
		{"workspaces", "workspaces"},
		{"projects", "projects"},
		{"channels", "channels"},
		{"members", "channel_members"},
		{"messages", "messages"},
		{"deliveries", "deliveries"},
		{"native_run_bindings", "sessions"},
		{"turns", "turns"},
		{"tasks", "tasks"},
		{"mandates", "mandates"},
		{"coordination_assignments", "assignments"},
		{"task_attempts", "attempts"},
		{"task_submissions", "submissions"},
		{"task_review_decisions", "reviews"},
		{"artifacts", "artifacts"},
		{"artifact_versions", "artifact_versions"},
		{"task_submission_artifacts", "submission_artifacts"},
		{"task_dependencies", "task_dependencies"},
		{"task_work_inputs", "task_work_inputs"},
		{"task_constraint_impacts", "task_constraint_impacts"},
		{"workspace_operations", "workspace_operations"},
		{"project_experiences", "project_experiences"},
		{"mutation_idempotency", "idempotency_keys"},
		{"resource_claims", "resource_claims"},
		{"delivery_artifact_read_grants", "artifact_read_grants"},
		{"agent_run_explanations", "run_explanations"},
		{"thread_state_revisions", "thread_state_revisions"},
		{"decision_requests", "decisions"},
		{"group_background_intents", "channel_dispatch_intents"},
		{"task_work_delegations", "task_work_delegations"},
		{"task_work_reports", "task_work_reports"},
		{"task_work_handbacks", "task_work_handbacks"},
		{"thread_corrections", "thread_corrections"},
		{"chat_discussions", "channel_discussions"},
		{"chat_discussion_events", "channel_discussion_events"},
	}
	for _, pair := range countPairs {
		var sCnt, dCnt int
		if err := src.QueryRow(`SELECT COUNT(*) FROM ` + pair[0]).Scan(&sCnt); err != nil {
			t.Fatal(err)
		}
		if err := dst.QueryRow(`SELECT COUNT(*) FROM ` + pair[1]).Scan(&dCnt); err != nil {
			t.Fatal(err)
		}
		if sCnt != dCnt {
			t.Fatalf("count mismatch %s(%d) != %s(%d)", pair[0], sCnt, pair[1], dCnt)
		}
	}

	var wg1, wg2, wgDst int
	if err := src.QueryRow(`SELECT COUNT(*) FROM workspace_grants`).Scan(&wg1); err != nil {
		t.Fatal(err)
	}
	if err := src.QueryRow(`SELECT COUNT(*) FROM workspace_write_grants`).Scan(&wg2); err != nil {
		t.Fatal(err)
	}
	if err := dst.QueryRow(`SELECT COUNT(*) FROM workspace_grants`).Scan(&wgDst); err != nil {
		t.Fatal(err)
	}
	if wg1+wg2 != wgDst {
		t.Fatalf("workspace_grants mismatch: %d+%d != %d", wg1, wg2, wgDst)
	}

	var wrSrc, wrDst int
	if err := src.QueryRow(`SELECT COUNT(*) FROM chat_discussion_work_returns`).Scan(&wrSrc); err != nil {
		t.Fatal(err)
	}
	if err := dst.QueryRow(`SELECT COUNT(*) FROM channel_discussions WHERE work_return_handback_id IS NOT NULL`).Scan(&wrDst); err != nil {
		t.Fatal(err)
	}
	if wrSrc != wrDst {
		t.Fatalf("discussion work return mismatch: src=%d dst=%d", wrSrc, wrDst)
	}

	var drvSrc, drvDst int
	if err := src.QueryRow(`SELECT COUNT(*) FROM decision_request_versions`).Scan(&drvSrc); err != nil {
		t.Fatal(err)
	}
	if err := dst.QueryRow(`SELECT coalesce(SUM(json_array_length(version_history_json)), 0) FROM decisions`).Scan(&drvDst); err != nil {
		t.Fatal(err)
	}
	if drvSrc != drvDst {
		t.Fatalf("decision_request_versions dropped rows! src=%d dst_history_sum=%d", drvSrc, drvDst)
	}

	var ansSrc, thAnsSrc, ansDst int
	if err := src.QueryRow(`SELECT COUNT(*) FROM decision_answers`).Scan(&ansSrc); err != nil {
		t.Fatal(err)
	}
	if tableExists(src, "decision_thread_answers") {
		if err := src.QueryRow(`SELECT COUNT(*) FROM decision_thread_answers`).Scan(&thAnsSrc); err != nil {
			t.Fatal(err)
		}
	}
	if err := dst.QueryRow(`SELECT COUNT(*) FROM decisions WHERE status='answered'`).Scan(&ansDst); err != nil {
		t.Fatal(err)
	}
	if ansSrc+thAnsSrc != ansDst {
		t.Fatalf("answered decisions mismatch: %d+%d != %d", ansSrc, thAnsSrc, ansDst)
	}

	var defaultTopicSplit int
	if err := dst.QueryRow(`
		SELECT COUNT(*) FROM channel_policies cp
		JOIN threads th ON th.id = cp.thread_id
		WHERE th.topic_key = ''`).Scan(&defaultTopicSplit); err != nil {
		t.Fatal(err)
	}
	if defaultTopicSplit != 0 {
		t.Fatalf("default topic '' split into thread-scoped channel_policies (%d rows)!", defaultTopicSplit)
	}

	type chPair struct{ cid, gid string }
	var chPairs []chPair
	chRows, err := src.Query(`SELECT c.id, c.legacy_group_id FROM channels c ORDER BY c.id`)
	if err != nil {
		t.Fatal(err)
	}
	for chRows.Next() {
		var p chPair
		if err := chRows.Scan(&p.cid, &p.gid); err != nil {
			chRows.Close()
			t.Fatal(err)
		}
		chPairs = append(chPairs, p)
	}
	if err := chRows.Err(); err != nil {
		chRows.Close()
		t.Fatal(err)
	}
	chRows.Close()

	for _, cp := range chPairs {
		cid, gid := cp.cid, cp.gid
		var expCoord sql.NullString
		_ = src.QueryRow(`SELECT r.member_id FROM group_coordinator_bindings b JOIN group_coordinator_binding_revisions r USING(group_id,revision) WHERE b.group_id=?`, gid).Scan(&expCoord)
		var expWorkers sql.NullString
		_ = src.QueryRow(`SELECT r.allowed_worker_ids FROM group_dispatch_policies p JOIN group_dispatch_policy_revisions r USING(group_id,revision) WHERE p.group_id=?`, gid).Scan(&expWorkers)
		var expAllowWS, expAllowPrep, expEnabled sql.NullInt64
		_ = src.QueryRow(`
			SELECT cpr.enabled, cpr.allow_preparation, coalesce(cwpr.allow_workspace_changes, 0)
			FROM chat_policies cp
			JOIN chat_policy_revisions cpr USING(group_id,topic_id,revision)
			LEFT JOIN chat_workspace_policy_revisions cwpr USING(group_id,topic_id,revision)
			WHERE cp.group_id=? AND cp.topic_id=''`, gid).Scan(&expEnabled, &expAllowPrep, &expAllowWS)
		var expMaxHops sql.NullInt64
		_ = src.QueryRow(`SELECT max_invite_hops FROM chat_discussion_policy_revisions WHERE group_id=? AND topic_id='' ORDER BY revision DESC LIMIT 1`, gid).Scan(&expMaxHops)

		if expCoord.Valid || expWorkers.Valid || expEnabled.Valid || expMaxHops.Valid {
			var gotCoord sql.NullString
			var gotWorkers string
			var gotEnabled, gotPrep, gotWS, gotHops int
			if err := dst.QueryRow(`SELECT coordinator_member_id, allowed_worker_ids_json, enabled, allow_preparation, allow_workspace_changes, max_invite_hops FROM channel_policies WHERE channel_id=? AND thread_id IS NULL AND is_current=1`, cid).
				Scan(&gotCoord, &gotWorkers, &gotEnabled, &gotPrep, &gotWS, &gotHops); err != nil {
				t.Fatalf("channel %s missing current channel-wide policy: %v", cid, err)
			}
			if expCoord.Valid && (!gotCoord.Valid || gotCoord.String != expCoord.String) {
				t.Fatalf("channel %s current coordinator=%v want=%v", cid, gotCoord, expCoord)
			}
			if expWorkers.Valid && gotWorkers != expWorkers.String {
				t.Fatalf("channel %s current workers=%q want=%q", cid, gotWorkers, expWorkers.String)
			}
			if expEnabled.Valid && (gotEnabled != int(expEnabled.Int64) || gotPrep != int(expAllowPrep.Int64) || gotWS != int(expAllowWS.Int64)) {
				t.Fatalf("channel %s current default-topic chat policy mismatch: got=(%d,%d,%d) want=(%d,%d,%d)",
					cid, gotEnabled, gotPrep, gotWS, expEnabled.Int64, expAllowPrep.Int64, expAllowWS.Int64)
			}
			if expMaxHops.Valid && gotHops != int(expMaxHops.Int64) {
				t.Fatalf("channel %s current default-topic max_invite_hops=%d want=%d", cid, gotHops, expMaxHops.Int64)
			}
		}

		cr, err := src.Query(`SELECT member_id FROM group_coordinator_binding_revisions WHERE group_id=?`, gid)
		if err != nil {
			t.Fatal(err)
		}
		var coordMembers []string
		for cr.Next() {
			var m string
			if err := cr.Scan(&m); err != nil {
				cr.Close()
				t.Fatal(err)
			}
			coordMembers = append(coordMembers, m)
		}
		if err := cr.Err(); err != nil {
			cr.Close()
			t.Fatal(err)
		}
		cr.Close()
		for _, m := range coordMembers {
			var cnt int
			if err := dst.QueryRow(`SELECT COUNT(*) FROM channel_policies WHERE channel_id=? AND thread_id IS NULL AND coordinator_member_id=?`, cid, m).Scan(&cnt); err != nil {
				t.Fatal(err)
			}
			if cnt == 0 {
				t.Fatalf("channel %s lost coordinator revision member %s", cid, m)
			}
		}
	}

	type ntPair struct{ cid, topic string }
	var ntPairs []ntPair
	ntRows, err := src.Query(`
		SELECT c.id, t.topic_id
		FROM (SELECT group_id, topic_id FROM chat_policies WHERE topic_id<>''
		      UNION SELECT group_id, topic_id FROM chat_discussion_policy_revisions WHERE topic_id<>'') t
		JOIN channels c ON c.legacy_group_id=t.group_id`)
	if err != nil {
		t.Fatal(err)
	}
	for ntRows.Next() {
		var p ntPair
		if err := ntRows.Scan(&p.cid, &p.topic); err != nil {
			ntRows.Close()
			t.Fatal(err)
		}
		ntPairs = append(ntPairs, p)
	}
	if err := ntRows.Err(); err != nil {
		ntRows.Close()
		t.Fatal(err)
	}
	ntRows.Close()

	for _, np := range ntPairs {
		cid, topic := np.cid, np.topic
		thrID := deterministicThreadID(cid, topic)
		var expEnabled, expMaxAdm, expHops int
		errChat := src.QueryRow(`SELECT cpr.enabled, cpr.max_admissions FROM chat_policies cp JOIN chat_policy_revisions cpr USING(group_id,topic_id,revision) JOIN channels c ON c.legacy_group_id=cp.group_id WHERE c.id=? AND cp.topic_id=?`, cid, topic).Scan(&expEnabled, &expMaxAdm)
		errDisc := src.QueryRow(`SELECT max_invite_hops FROM chat_discussion_policy_revisions r JOIN channels c ON c.legacy_group_id=r.group_id WHERE c.id=? AND r.topic_id=? ORDER BY revision DESC LIMIT 1`, cid, topic).Scan(&expHops)

		var gotEnabled, gotMaxAdm, gotHops int
		if err := dst.QueryRow(`SELECT enabled, max_admissions, max_invite_hops FROM channel_policies WHERE channel_id=? AND thread_id=? AND is_current=1`, cid, thrID).Scan(&gotEnabled, &gotMaxAdm, &gotHops); err != nil {
			t.Fatalf("thread %s (%s) missing current policy: %v", cid, topic, err)
		}
		if errChat == nil && (gotEnabled != expEnabled || gotMaxAdm != expMaxAdm) {
			t.Fatalf("thread %s (%s) current chat policy mismatch: got=(%d,%d) want=(%d,%d)", cid, topic, gotEnabled, gotMaxAdm, expEnabled, expMaxAdm)
		}
		if errDisc == nil && gotHops != expHops {
			t.Fatalf("thread %s (%s) current discussion max_invite_hops=%d want=%d", cid, topic, gotHops, expHops)
		}
	}
}

func TestIndependentValidatorSyntheticAndFiveTrialDBs(t *testing.T) {
	t.Parallel()

	if len(v48SourceTableDisposition) != 100 {
		t.Fatalf("v48SourceTableDisposition len=%d, want 100", len(v48SourceTableDisposition))
	}
	migratedRules, retiredRules := 0, 0
	for _, rule := range v48SourceTableDisposition {
		if rule.Disposition == "explicitly_retired" {
			retiredRules++
		} else {
			migratedRules++
		}
	}
	if migratedRules != 78 || retiredRules != 22 {
		t.Fatalf("unexpected v48 disposition split: migrated=%d retired=%d, want 78/22", migratedRules, retiredRules)
	}

	trialDir := strings.TrimSpace(os.Getenv("AGENT_WORKSPACE_TRIAL_DIR"))
	explicitEnv := trialDir != ""
	if !explicitEnv {
		trialDir = filepath.Join("..", "..", ".local", "trial")
	}
	_, trialStatErr := os.Stat(trialDir)
	if trialStatErr != nil && explicitEnv {
		t.Fatalf("AGENT_WORKSPACE_TRIAL_DIR=%q unavailable: %v", trialDir, trialStatErr)
	}

	samples := []struct{ name, rel string }{
		{"v22", "20261119-project-identity.KO8u2ObG/legacy/workspace.db"},
		{"v33", "20261124-project-identity-master/v33-predecessor/data/workspace.db"},
		{"v35", "20261124-project-identity-master/v22-to-v35-final/data/workspace.db"},
		{"v48_producer", "20261126-execute-b/6c-producer-diagnosis/A/workspace.db"},
		{"v48_successor", "20261126-execute-capability-ci/worker5/successor-proof.db"},
	}

	type sampleReport struct {
		Sample      string `json:"sample"`
		SourceVer   int    `json:"source_version"`
		ChannelPols int    `json:"channel_policies_rows"`
		Decisions   int    `json:"decisions_rows"`
		Passed      bool   `json:"passed"`
	}
	var repsMu sync.Mutex
	var reps []sampleReport

	t.Run("suite", func(t *testing.T) {
		t.Run("synthetic_and_faults", func(t *testing.T) {
			t.Parallel()
			synDir := t.TempDir()
			synDB := filepath.Join(synDir, "syn_v48.db")
			buildSyntheticMisalignedV48(t, synDB)
			beforeSHA := fileSHA256(t, synDB)

			t.Run("cases", func(t *testing.T) {
				t.Run("synthetic", func(t *testing.T) {
					t.Parallel()
					wDir := t.TempDir()
					synTarget := filepath.Join(wDir, "syn_target.db")
					if err := copyFileStrict(synDB, synTarget); err != nil {
						t.Fatal(err)
					}
					stSyn, err := Open(synTarget)
					if err != nil {
						t.Fatalf("Open(synthetic misaligned v48) failed: %v", err)
					}
					if err := stSyn.Close(); err != nil {
						t.Fatalf("Close(synthetic target) failed: %v", err)
					}
					verifyLosslessIndependent(t, synDB, synTarget)

					dstSyn, err := openReadOnlySQLite(synTarget)
					if err != nil {
						t.Fatal(err)
					}
					defer dstSyn.Close()
					var histLen int
					if err := dstSyn.QueryRow(`SELECT json_array_length(version_history_json) FROM decisions WHERE id='dec_multi'`).Scan(&histLen); err != nil || histLen != 3 {
						t.Fatalf("dec_multi version_history_json length=%d err=%v, want 3", histLen, err)
					}
					var clarStatus string
					var clarAnswer sql.NullString
					if err := dstSyn.QueryRow(`SELECT status, answer_text FROM decisions WHERE id='dec_clar'`).Scan(&clarStatus, &clarAnswer); err != nil || clarStatus != "answered" || !clarAnswer.Valid || clarAnswer.String != "col_a" {
						t.Fatalf("dec_clar status=%q answer=%v err=%v, want answered/col_a", clarStatus, clarAnswer, err)
					}
					srcSyn, err := openReadOnlySQLite(synDB)
					if err != nil {
						t.Fatal(err)
					}
					defer srcSyn.Close()
					var srcDepartedWithdrawn sql.NullString
					if err := srcSyn.QueryRow(`SELECT withdrawn_at FROM decision_requests WHERE id='dec_clar_departed'`).Scan(&srcDepartedWithdrawn); err != nil || !srcDepartedWithdrawn.Valid || srcDepartedWithdrawn.String == "" {
						t.Fatalf("source dec_clar_departed withdrawn_at=%v err=%v, want non-NULL set by legacy trigger", srcDepartedWithdrawn, err)
					}
					var depStatus string
					var depAnswer, depWithdrawn sql.NullString
					if err := dstSyn.QueryRow(`SELECT status, answer_text, withdrawn_at FROM decisions WHERE id='dec_clar_departed'`).Scan(&depStatus, &depAnswer, &depWithdrawn); err != nil || depStatus != "answered" || !depAnswer.Valid || depAnswer.String != "yes" || depWithdrawn.Valid {
						t.Fatalf("dec_clar_departed status=%q answer=%v withdrawn_at=%v err=%v, want answered/yes/NULL", depStatus, depAnswer, depWithdrawn, err)
					}
					var chRevCnt int
					if err := dstSyn.QueryRow(`SELECT COUNT(*) FROM channel_policies WHERE channel_id='chn_syn' AND thread_id IS NULL`).Scan(&chRevCnt); err != nil || chRevCnt != 4 {
						t.Fatalf("chn_syn channel-wide policy revisions=%d err=%v, want 4", chRevCnt, err)
					}
					var thRevCnt int
					if err := dstSyn.QueryRow(`SELECT COUNT(*) FROM channel_policies WHERE channel_id='chn_syn' AND thread_id=?`, deterministicThreadID("chn_syn", "t1")).Scan(&thRevCnt); err != nil || thRevCnt != 3 {
						t.Fatalf("chn_syn t1 policy revisions=%d err=%v, want 3", thRevCnt, err)
					}
				})

				for _, stage := range []string{"after_messages", "before_rename"} {
					stage := stage
					t.Run("fault_"+stage, func(t *testing.T) {
						t.Parallel()
						fDir := t.TempDir()
						target := filepath.Join(fDir, "fault.db")
						if err := copyFileStrict(synDB, target); err != nil {
							t.Fatal(err)
						}
						targetBefore := fileSHA256(t, target)
						injected := errors.New("injected fault at " + stage)
						_, err := openStore(target, OpenOptions{SyncMode: SyncFull}, func(s string) error {
							if s == stage {
								return injected
							}
							return nil
						})
						if !errors.Is(err, injected) {
							t.Fatalf("expected injected fault at %s, got %v", stage, err)
						}
						if after := fileSHA256(t, target); after != targetBefore {
							t.Fatalf("fault injection at %s mutated target db", stage)
						}
						assertNoMigratingTempFiles(t, fDir)
					})
				}
			})

			if fileSHA256(t, synDB) != beforeSHA {
				t.Fatalf("synDB mutated")
			}
		})

		if trialStatErr == nil {
			for _, s := range samples {
				s := s
				t.Run("sample_"+s.name, func(t *testing.T) {
					t.Parallel()
					orig := filepath.Join(trialDir, s.rel)
					if _, err := os.Stat(orig); err != nil {
						t.Fatalf("required trial DB %s missing: %v", orig, err)
					}
					origBefore := fileSHA256(t, orig)

					wDir := t.TempDir()
					work := filepath.Join(wDir, "workspace.db")
					if err := copyFileStrict(orig, work); err != nil {
						t.Fatal(err)
					}
					for _, suf := range []string{"-wal", "-shm"} {
						if err := copyOptionalSidecar(orig+suf, work+suf); err != nil {
							t.Fatal(err)
						}
					}
					normPath, srcVer, cleanup, err := normalizeLegacyToV48(work)
					if err != nil {
						t.Fatalf("normalize %s: %v", s.name, err)
					}
					defer cleanup()

					dstPath := filepath.Join(wDir, "migrated.db")
					if err := copyFileStrict(normPath, dstPath); err != nil {
						t.Fatal(err)
					}
					if normPath == work {
						for _, suf := range []string{"-wal", "-shm"} {
							if err := copyOptionalSidecar(normPath+suf, dstPath+suf); err != nil {
								t.Fatal(err)
							}
						}
					}
					st, err := Open(dstPath)
					if err != nil {
						t.Fatalf("Open(%s) failed: %v", s.name, err)
					}
					if err := st.Close(); err != nil {
						t.Fatalf("Close(%s) failed: %v", s.name, err)
					}
					verifyLosslessIndependent(t, normPath, dstPath)

					dst, err := openReadOnlySQLite(dstPath)
					if err != nil {
						t.Fatal(err)
					}
					var cpCnt, decCnt int
					if err := dst.QueryRow(`SELECT COUNT(*) FROM channel_policies`).Scan(&cpCnt); err != nil {
						dst.Close()
						t.Fatal(err)
					}
					if err := dst.QueryRow(`SELECT COUNT(*) FROM decisions`).Scan(&decCnt); err != nil {
						dst.Close()
						t.Fatal(err)
					}
					dst.Close()

					if fileSHA256(t, orig) != origBefore {
						t.Fatalf("original trial DB %s mutated!", s.name)
					}
					repsMu.Lock()
					reps = append(reps, sampleReport{Sample: s.name, SourceVer: srcVer, ChannelPols: cpCnt, Decisions: decCnt, Passed: true})
					repsMu.Unlock()
				})
			}
		}
	})

	if trialStatErr != nil {
		t.Run("samples", func(t *testing.T) {
			t.Skipf("trial samples directory %q not present in isolated environment", trialDir)
		})
		return
	}

	sort.Slice(reps, func(i, j int) bool { return reps[i].Sample < reps[j].Sample })
	raw, _ := json.MarshalIndent(reps, "", "  ")
	t.Logf("5-trial verification summary:\n%s", string(raw))
}
