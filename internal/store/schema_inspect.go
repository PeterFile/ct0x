package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

func deterministicThreadID(channelID, topicKey string) string {
	sum := sha256.Sum256([]byte(channelID + "\x00" + topicKey))
	return "thr_" + hex.EncodeToString(sum[:])[:24]
}

const (
	TargetUserTablesCount           = 46
	TargetBusinessTablesCount       = 44
	TargetForeignKeysCount          = 173
	TargetIndexesTotalCount         = 115
	TargetAutoIndexesCount          = 72
	TargetExplicitIndexesCount      = 43
	TargetPartialUniqueIndexesCount = 11
	TargetTriggersCount             = 28
)

type SchemaCounts struct {
	Tables               int      `json:"tables"`
	UserTables           int      `json:"user_tables"`
	ForeignKeys          int      `json:"foreign_keys"`
	IndexesTotal         int      `json:"indexes_total"`
	AutoIndexes          int      `json:"auto_indexes"`
	ExplicitIndexes      int      `json:"explicit_indexes"`
	PartialUniqueIndexes int      `json:"partial_unique_indexes"`
	Triggers             int      `json:"triggers"`
	JoinTriggers         int      `json:"multi_table_join_triggers"`
	Views                int      `json:"views"`
	UserVersion          int      `json:"user_version"`
	TableNames           []string `json:"table_names,omitempty"`
	TriggerNames         []string `json:"trigger_names,omitempty"`
}

func (c SchemaCounts) ValidateTargetV1() error {
	if c.Tables != TargetUserTablesCount ||
		c.UserTables != TargetUserTablesCount ||
		c.ForeignKeys != TargetForeignKeysCount ||
		c.IndexesTotal != TargetIndexesTotalCount ||
		c.AutoIndexes != TargetAutoIndexesCount ||
		c.ExplicitIndexes != TargetExplicitIndexesCount ||
		c.PartialUniqueIndexes != TargetPartialUniqueIndexesCount ||
		c.Triggers != TargetTriggersCount ||
		c.JoinTriggers != 0 ||
		c.Views != 0 ||
		c.UserVersion != TargetUserVersion {
		return fmt.Errorf("target_v1 对象计数不符合 Y-46 r3 契约：tables=%d user_tables=%d fk=%d indexes=%d(auto=%d,explicit=%d,partial_unique=%d) triggers=%d join_triggers=%d views=%d user_version=%d",
			c.Tables, c.UserTables, c.ForeignKeys, c.IndexesTotal, c.AutoIndexes, c.ExplicitIndexes, c.PartialUniqueIndexes, c.Triggers, c.JoinTriggers, c.Views, c.UserVersion)
	}
	return nil
}

func InspectSchemaCounts(db *sql.DB) (SchemaCounts, error) {
	var c SchemaCounts
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&c.UserVersion); err != nil {
		return c, err
	}
	rows, err := db.Query(`SELECT type, name, coalesce(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var typ, name, ddl string
		if err := rows.Scan(&typ, &name, &ddl); err != nil {
			return c, err
		}
		switch typ {
		case "table":
			c.Tables++
			if !strings.HasPrefix(name, "sqlite_") {
				c.UserTables++
				c.TableNames = append(c.TableNames, name)
			}
		case "index":
			c.IndexesTotal++
			if strings.HasPrefix(name, "sqlite_autoindex_") {
				c.AutoIndexes++
			} else {
				c.ExplicitIndexes++
				uDDL := strings.ToUpper(ddl)
				if strings.Contains(uDDL, "UNIQUE INDEX") && strings.Contains(uDDL, " WHERE ") {
					c.PartialUniqueIndexes++
				}
			}
		case "trigger":
			c.Triggers++
			c.TriggerNames = append(c.TriggerNames, name)
			if strings.Contains(strings.ToUpper(ddl), " JOIN ") {
				c.JoinTriggers++
			}
		case "view":
			c.Views++
		}
	}
	if err := rows.Err(); err != nil {
		return c, err
	}
	for _, tbl := range c.TableNames {
		quoted := strings.ReplaceAll(tbl, `"`, `""`)
		fkRows, err := db.Query(fmt.Sprintf(`PRAGMA foreign_key_list("%s")`, quoted))
		if err != nil {
			return c, err
		}
		seen := map[int]struct{}{}
		for fkRows.Next() {
			var id, seq int
			var table, from, to, onUpd, onDel, match string
			if err := fkRows.Scan(&id, &seq, &table, &from, &to, &onUpd, &onDel, &match); err != nil {
				fkRows.Close()
				return c, err
			}
			seen[id] = struct{}{}
		}
		if err := fkRows.Err(); err != nil {
			fkRows.Close()
			return c, err
		}
		fkRows.Close()
		c.ForeignKeys += len(seen)
	}
	return c, nil
}

func CheckIntegrityAndFK(db *sql.DB) (string, int, error) {
	var ic string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ic); err != nil {
		return "", 0, err
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return ic, 0, err
	}
	defer rows.Close()
	fkViolations := 0
	for rows.Next() {
		var tbl, parent string
		var rowid, fkid sql.NullInt64
		if err := rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			return ic, fkViolations, err
		}
		fkViolations++
	}
	return ic, fkViolations, rows.Err()
}

type SourceTableRule struct {
	Disposition string   `json:"disposition"`
	Targets     []string `json:"target_tables"`
	Category    string   `json:"category"`
	Rationale   string   `json:"rationale"`
}

var v48SourceTableDisposition = map[string]SourceTableRule{
	"workspaces":                              {Disposition: "migrated_direct", Targets: []string{"workspaces"}, Category: "domain_core", Rationale: "Direct 1:1 migration"},
	"projects":                                {Disposition: "migrated_converged", Targets: []string{"projects"}, Category: "domain_core", Rationale: "Merged with project_directories; default_policy_tier='chat_only'"},
	"project_directories":                     {Disposition: "migrated_converged", Targets: []string{"projects"}, Category: "domain_core", Rationale: "Merged into projects.root_path (non-unique) + projects.node_id"},
	"channels":                                {Disposition: "migrated_direct", Targets: []string{"channels"}, Category: "domain_core", Rationale: "Direct 1:1 migration; legacy_group_id removed"},
	"groups":                                  {Disposition: "migrated_converged", Targets: []string{"channels"}, Category: "dual_track_shadow", Rationale: "1:1 legacy shadow of channels; all identity/name/description preserved in channels"},
	"members":                                 {Disposition: "migrated_direct", Targets: []string{"channel_members"}, Category: "domain_core", Rationale: "Direct 1:1 migration scoped by (project_id, channel_id)"},
	"chat_policies":                           {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Current-head pointer preserved via channel_policies.is_current=1 (topic_id='' folded into channel-wide thread_id IS NULL)"},
	"chat_policy_revisions":                   {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "All revisions migrated into channel-wide (topic_id='') or thread-scoped channel_policies rows via independent carry-forward"},
	"chat_policy_scopes":                      {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "scope_kind and command_source_id merged into channel_policies"},
	"chat_automatic_text_policy_revisions":    {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Merged into channel_policies.allow_auto_text"},
	"chat_discussion_policy_revisions":        {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Merged into channel_policies.max_invite_hops via independent carry-forward"},
	"chat_investigation_policy_revisions":     {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Merged into channel_policies.investigation_scope_json + tier='read_only_collab'"},
	"chat_workspace_policy_revisions":         {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Merged into channel_policies.allow_workspace_changes + tier='authorized_write'"},
	"group_coordinator_bindings":              {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Current coordinator pointer preserved via channel-wide channel_policies.is_current=1"},
	"group_coordinator_binding_revisions":     {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "All coordinator binding revisions migrated into channel-wide channel_policies.coordinator_member_id"},
	"group_dispatch_policies":                 {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Current dispatch policy pointer preserved via channel-wide channel_policies.is_current=1"},
	"group_dispatch_policy_revisions":         {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "All allowed_worker_ids revisions migrated into channel-wide channel_policies.allowed_worker_ids_json"},
	"workspace_grants":                        {Disposition: "migrated_converged", Targets: []string{"workspace_grants"}, Category: "grants", Rationale: "Migrated 1:1 with scope='read_only' (multi-dir partial unique per resource_key)"},
	"workspace_write_grants":                  {Disposition: "migrated_converged", Targets: []string{"workspace_grants"}, Category: "grants", Rationale: "Migrated 1:1 with scope='read_write' (multi-dir partial unique per resource_key)"},
	"delivery_artifact_read_grants":           {Disposition: "migrated_direct", Targets: []string{"artifact_read_grants"}, Category: "grants", Rationale: "Migrated 1:1 into artifact_read_grants"},
	"thread_routing_topics":                   {Disposition: "migrated_converged", Targets: []string{"threads"}, Category: "threads", Rationale: "Merged title, issue_id, origin_message_id into threads"},
	"thread_routing_links":                    {Disposition: "migrated_converged", Targets: []string{"messages", "task_thread_links"}, Category: "threads", Rationale: "reply_to_message_id merged into messages; task_id link merged into task_thread_links"},
	"thread_state_heads":                      {Disposition: "migrated_converged", Targets: []string{"thread_state_revisions"}, Category: "threads", Rationale: "Head pointer preserved via thread_state_revisions.is_head=1"},
	"thread_state_revisions":                  {Disposition: "migrated_direct", Targets: []string{"thread_state_revisions"}, Category: "threads", Rationale: "All revisions, invalidations, confirmed_at_correction_tip, and coverage positions migrated 1:1"},
	"messages":                                {Disposition: "migrated_converged", Targets: []string{"messages"}, Category: "messaging", Rationale: "Merged with message_log.sequence, message_command_sources, and message_quotes"},
	"message_log":                             {Disposition: "migrated_converged", Targets: []string{"messages"}, Category: "dual_track_shadow", Rationale: "1:1 sequence shadow merged into messages.sequence"},
	"message_command_sources":                 {Disposition: "migrated_converged", Targets: []string{"messages"}, Category: "messaging", Rationale: "Merged into messages.source_kind and messages.command_source_id"},
	"message_quotes":                          {Disposition: "migrated_converged", Targets: []string{"messages"}, Category: "messaging", Rationale: "Merged into messages.reply_to_message_id, quote_excerpt, quoted_source_kind"},
	"conversations":                           {Disposition: "migrated_converged", Targets: []string{"threads", "sessions", "turns"}, Category: "dual_track_shadow", Rationale: "Per-member topic context converged into threads + sessions + turns(project_id, channel_id, thread_id, member_id)"},
	"deliveries":                              {Disposition: "migrated_direct", Targets: []string{"deliveries", "wakeups"}, Category: "messaging", Rationale: "Delivery acks migrated 1:1; decoupled wakeups projected 1:1 into wakeups"},
	"native_run_bindings":                     {Disposition: "migrated_direct", Targets: []string{"sessions"}, Category: "execution", Rationale: "Migrated 1:1 into sessions preserving profile_sha256, binding_json, native_ref_json, and resume chain"},
	"turns":                                   {Disposition: "migrated_direct", Targets: []string{"turns"}, Category: "execution", Rationale: "Migrated 1:1 into turns with process-group/boot identity columns ready"},
	"agent_run_explanations":                  {Disposition: "migrated_direct", Targets: []string{"run_explanations"}, Category: "execution", Rationale: "Migrated 1:1 into immutable run_explanations"},
	"tasks":                                   {Disposition: "migrated_direct", Targets: []string{"tasks", "task_thread_links"}, Category: "tasks", Rationale: "Migrated 1:1 into tasks; topic associations normalized into task_thread_links"},
	"mandates":                                {Disposition: "migrated_converged", Targets: []string{"mandates", "task_thread_links"}, Category: "authorization", Rationale: "Migrated 1:1 into immutable mandates with routing_decisions and task_coordination merged"},
	"routing_decisions":                       {Disposition: "migrated_converged", Targets: []string{"mandates"}, Category: "authorization", Rationale: "1:1 with mandates; routing_decision_id, kind, and reason merged into mandates"},
	"task_coordination":                       {Disposition: "migrated_converged", Targets: []string{"mandates", "task_thread_links"}, Category: "authorization", Rationale: "current_mandate_id and authority_generation merged into mandates"},
	"task_dependencies":                       {Disposition: "migrated_converged", Targets: []string{"task_dependencies"}, Category: "tasks", Rationale: "Migrated 1:1 into task_dependencies"},
	"task_artifact_dependencies":              {Disposition: "migrated_converged", Targets: []string{"task_dependencies"}, Category: "tasks", Rationale: "Pinned submission/artifact/version merged into task_dependencies"},
	"chat_repair_links":                       {Disposition: "migrated_converged", Targets: []string{"task_lineage"}, Category: "lineage", Rationale: "Migrated 1:1 into task_lineage(kind='repair')"},
	"chat_repair_artifact_versions":           {Disposition: "migrated_converged", Targets: []string{"task_lineage"}, Category: "lineage", Rationale: "Merged into task_lineage.parent_artifact_versions_json"},
	"task_successors":                         {Disposition: "migrated_converged", Targets: []string{"task_lineage"}, Category: "lineage", Rationale: "Migrated 1:1 into task_lineage(kind='successor')"},
	"coordination_assignments":                {Disposition: "migrated_direct", Targets: []string{"assignments"}, Category: "tasks", Rationale: "Migrated 1:1 into assignments with partial active uniqueness"},
	"task_attempts":                           {Disposition: "migrated_converged", Targets: []string{"attempts"}, Category: "tasks", Rationale: "Migrated 1:1 into attempts merged with coordination_assignment_attempts"},
	"coordination_assignment_attempts":        {Disposition: "migrated_converged", Targets: []string{"attempts"}, Category: "tasks", Rationale: "assignment_id merged into attempts.assignment_id"},
	"task_work_inputs":                        {Disposition: "migrated_converged", Targets: []string{"task_work_inputs"}, Category: "tasks", Rationale: "Migrated 1:1 into converged task_work_inputs"},
	"task_work_input_consumptions":            {Disposition: "migrated_converged", Targets: []string{"task_work_inputs"}, Category: "tasks", Rationale: "Merged into task_work_inputs(status='consumed', consumed_*)"},
	"task_work_input_returns":                 {Disposition: "migrated_converged", Targets: []string{"task_work_inputs"}, Category: "tasks", Rationale: "Merged into task_work_inputs(status='returned', return_*)"},
	"task_constraint_impacts":                 {Disposition: "migrated_direct", Targets: []string{"task_constraint_impacts"}, Category: "tasks", Rationale: "Migrated 1:1 into task_constraint_impacts"},
	"task_submissions":                        {Disposition: "migrated_converged", Targets: []string{"submissions"}, Category: "tasks", Rationale: "Migrated 1:1 into submissions merged with chat_submission_notices"},
	"chat_submission_notices":                 {Disposition: "migrated_converged", Targets: []string{"submissions"}, Category: "tasks", Rationale: "1:1 notice message link merged into submissions.notice_message_id"},
	"task_review_decisions":                   {Disposition: "migrated_converged", Targets: []string{"reviews"}, Category: "tasks", Rationale: "Migrated 1:1 into immutable reviews merged with chat_review_notices"},
	"chat_review_notices":                     {Disposition: "migrated_converged", Targets: []string{"reviews"}, Category: "tasks", Rationale: "1:1 notice message link merged into reviews.notice_message_id"},
	"artifacts":                               {Disposition: "migrated_direct", Targets: []string{"artifacts"}, Category: "artifacts", Rationale: "Migrated 1:1 into artifacts"},
	"artifact_versions":                       {Disposition: "migrated_converged", Targets: []string{"artifact_versions"}, Category: "artifacts", Rationale: "Migrated 1:1 into artifact_versions merged with worker_artifact_publications"},
	"worker_artifact_publications":            {Disposition: "migrated_converged", Targets: []string{"artifact_versions"}, Category: "artifacts", Rationale: "source_operation_id and publication_idempotency_key merged into artifact_versions"},
	"task_submission_artifacts":               {Disposition: "migrated_direct", Targets: []string{"submission_artifacts"}, Category: "artifacts", Rationale: "Migrated 1:1 into submission_artifacts"},
	"decision_requests":                       {Disposition: "migrated_converged", Targets: []string{"decisions"}, Category: "decisions", Rationale: "Converged with decision_request_versions, decision_answers, and decision_thread_answers into decisions"},
	"decision_request_versions":               {Disposition: "migrated_converged", Targets: []string{"decisions"}, Category: "decisions", Rationale: "All versions 1..N preserved in decisions.version_history_json and latest version projected to top-level columns"},
	"decision_answers":                        {Disposition: "migrated_converged", Targets: []string{"decisions"}, Category: "decisions", Rationale: "Task-owner answer fields merged into decisions"},
	"resource_claims":                         {Disposition: "migrated_direct", Targets: []string{"resource_claims"}, Category: "locking", Rationale: "Migrated 1:1 into resource_claims"},
	"workspace_operations":                    {Disposition: "migrated_converged", Targets: []string{"workspace_operations"}, Category: "workspace_ops", Rationale: "Converged with workspace_operation_receipts into workspace_operations"},
	"workspace_operation_receipts":            {Disposition: "migrated_converged", Targets: []string{"workspace_operations"}, Category: "workspace_ops", Rationale: "Terminal/unknown outcome and observed hash merged into workspace_operations"},
	"project_experiences":                     {Disposition: "migrated_converged", Targets: []string{"project_experiences"}, Category: "experiences", Rationale: "Migrated 1:1 with inline retirement provenance and witness receipt"},
	"project_experience_retirements":          {Disposition: "migrated_converged", Targets: []string{"project_experiences"}, Category: "experiences", Rationale: "1:1 retirement metadata and replacement artifact version merged into project_experiences"},
	"project_experience_retirement_witnesses": {Disposition: "migrated_converged", Targets: []string{"project_experiences"}, Category: "experiences", Rationale: "1:1 retirement witness JSON merged into project_experiences.retirement_witness_json"},
	"mutation_idempotency":                    {Disposition: "migrated_direct", Targets: []string{"idempotency_keys"}, Category: "idempotency", Rationale: "Migrated 1:1 into idempotency_keys with SHA-256 payload digest"},
	"schema_migrations":                       {Disposition: "explicitly_retired", Targets: []string{"schema_meta"}, Category: "system_migration_ledger", Rationale: "Legacy v1..v48 version ledger superseded by PRAGMA user_version=100 + schema_meta(migrated_from='v48') + schema_migrated audit event"},
	"decision_work_input_boundary":            {Disposition: "explicitly_retired", Targets: []string{}, Category: "v48_compat_watermark", Rationale: "Single-row v48 transitional sequence cutoff separating pre/post-v48 decision work inputs; obsolete after atomic target_v1 migration"},
	"chat_candidates":                         {Disposition: "explicitly_retired", Targets: []string{"messages", "turns", "mandates"}, Category: "superseded_chat_intake_pipeline", Rationale: "Ephemeral v48 chat_intake/v1 candidate scratchpad (6B coupling debt); durable trigger messages, turns, and resulting mandates/tasks are fully migrated"},
	"chat_assessments":                        {Disposition: "explicitly_retired", Targets: []string{"mandates", "tasks", "task_lineage"}, Category: "superseded_chat_intake_pipeline", Rationale: "Ephemeral v48 chat_intake/v1 LLM assessment scratchpad (6B coupling debt); resulting routing_reason, mandates, tasks, and repair lineage are fully migrated"},
	"chat_intake_executions":                  {Disposition: "explicitly_retired", Targets: []string{"turns", "sessions"}, Category: "superseded_chat_intake_pipeline", Rationale: "Ephemeral v48 chat_intake/v1 turn-purpose bridge; turn and session(purpose='chat_intake/v1') records are fully migrated"},
	"chat_followup_routes":                    {Disposition: "explicitly_retired", Targets: []string{"task_work_inputs", "messages"}, Category: "superseded_chat_intake_pipeline", Rationale: "Intermediate v48 followup routing pointer; resulting task_work_inputs and reply/notice messages are fully migrated"},
	"chat_repair_candidates":                  {Disposition: "explicitly_retired", Targets: []string{"task_lineage", "reviews"}, Category: "superseded_chat_intake_pipeline", Rationale: "Intermediate v48 repair candidate JSON snapshot; authoritative repair linkage and review provenance are migrated in task_lineage and reviews"},
	"chat_repair_review_intakes":              {Disposition: "explicitly_retired", Targets: []string{"task_lineage", "deliveries", "reviews"}, Category: "superseded_chat_intake_pipeline", Rationale: "Intermediate v48 review-intake delivery glue; underlying review, notice message, delivery, and task_lineage rows are fully migrated"},
	"chat_workspace_scopes":                   {Disposition: "explicitly_retired", Targets: []string{"mandates", "workspace_grants", "workspace_operations"}, Category: "superseded_trigger_provenance_bridge", Rationale: "v48 11-JOIN trigger provenance bridge binding task_id to workspace resource_key; durable mandate, grant, and workspace_operations rows are fully migrated"},
	"chat_workspace_scope_grants":             {Disposition: "explicitly_retired", Targets: []string{"workspace_grants", "workspace_operations"}, Category: "superseded_trigger_provenance_bridge", Rationale: "v48 trigger provenance join duplicating workspace_write_grants fields per task; authoritative grant and operation records are fully migrated"},
	"coordination_triggers":                   {Disposition: "explicitly_retired", Targets: []string{"mandates", "messages"}, Category: "superseded_dispatch_queue_state", Rationale: "v48 intake trigger wrapper around message_log; origin_trigger_id and origin_message_id are preserved in mandates and original messages"},
	"coordination_decisions":                  {Disposition: "explicitly_retired", Targets: []string{"assignments", "turns"}, Category: "superseded_dispatch_queue_state", Rationale: "v48 coordinator assign/decline decision table; resulting assignment(decision_id, request_id, worker_member_id) and coordinator turns are fully migrated"},
	"coordination_dispatch_requests":          {Disposition: "explicitly_retired", Targets: []string{"assignments", "mandates"}, Category: "superseded_dispatch_queue_state", Rationale: "v48 dispatch queue request row; mandate_id and request_id are preserved in assignments and mandates"},
	"coordination_dispatch_state":             {Disposition: "explicitly_retired", Targets: []string{"wakeups", "assignments"}, Category: "superseded_dispatch_queue_state", Rationale: "v48 mutable dispatch retry state machine replaced by wakeups + assignments + attempts; all historical samples are settled"},
	"coordination_assignment_dispatch":        {Disposition: "explicitly_retired", Targets: []string{"wakeups", "deliveries", "assignments"}, Category: "superseded_dispatch_queue_state", Rationale: "v48 assignment-to-delivery dispatch queue glue replaced by wakeups + deliveries + assignments"},
	"task_work_deliveries":                    {Disposition: "explicitly_retired", Targets: []string{"deliveries", "wakeups", "task_work_inputs"}, Category: "superseded_trigger_provenance_bridge", Rationale: "v48 77-JOIN trigger provenance bridge for followup deliveries; underlying deliveries, wakeups, messages, and task_work_inputs are fully migrated"},
	"task_work_continuations":                 {Disposition: "explicitly_retired", Targets: []string{"attempts", "turns"}, Category: "superseded_trigger_provenance_bridge", Rationale: "v48 delivery-to-attempt continuation bridge; attempts.turn_id and turns.delivery_id already preserve the exact 1:1 linkage"},
	"decision_answer_wake_replacements":       {Disposition: "explicitly_retired", Targets: []string{"decisions", "wakeups", "turns"}, Category: "superseded_trigger_provenance_bridge", Rationale: "v48 74-JOIN trigger bridge for superseded decision answer wakeups; underlying decision answer, turns, deliveries, and wakeups are fully migrated"},
	"chat_automatic_text_group_imports":       {Disposition: "explicitly_retired", Targets: []string{}, Category: "superseded_chat_intake_pipeline", Rationale: "Legacy auto-text import table superseded by unified channel_policies"},
	"chat_automatic_text_routes":              {Disposition: "explicitly_retired", Targets: []string{}, Category: "superseded_chat_intake_pipeline", Rationale: "Legacy auto-text routing bridge superseded by unified Go transaction engine"},
	"chat_discussions":                        {Disposition: "migrated_converged", Targets: []string{"channel_discussions"}, Category: "discussions", Rationale: "Migrated 1:1 into Group D channel_discussions with inline work_return closure columns"},
	"chat_discussion_events":                  {Disposition: "migrated_direct", Targets: []string{"channel_discussion_events"}, Category: "discussions", Rationale: "Migrated 1:1 into Group D channel_discussion_events preserving step sequence, invitation chain, and delivery linkage"},
	"chat_discussion_work_returns":            {Disposition: "migrated_converged", Targets: []string{"channel_discussions"}, Category: "discussions", Rationale: "Merged into channel_discussions inline work_return_invitation_message_id, work_return_handback_id, work_return_message_id, work_return_delivery_id, and work_returned_at"},
	"decision_answer_consumptions":            {Disposition: "explicitly_retired", Targets: []string{"decisions", "wakeups"}, Category: "superseded_trigger_provenance_bridge", Rationale: "Legacy 77-JOIN trigger bridge superseded by single-pass Go transaction on decisions + wakeups"},
	"decision_thread_answers":                 {Disposition: "migrated_converged", Targets: []string{"decisions"}, Category: "decisions", Rationale: "Thread clarification answer fields merged into unified decisions"},
	"decision_thread_answer_consumptions":     {Disposition: "explicitly_retired", Targets: []string{"decisions", "wakeups"}, Category: "superseded_trigger_provenance_bridge", Rationale: "Legacy trigger bridge superseded by single-pass Go transaction"},
	"group_background_bindings":               {Disposition: "migrated_converged", Targets: []string{"channel_policies"}, Category: "policy_unified", Rationale: "Migrated into channel-wide channel_policies.allow_zero_member_preset=1"},
	"group_background_intents":                {Disposition: "migrated_direct", Targets: []string{"channel_dispatch_intents"}, Category: "messaging", Rationale: "Migrated 1:1 into Group A channel_dispatch_intents preserving sequence, source_id, route_kind, and delivery linkage"},
	"group_background_joins":                  {Disposition: "migrated_converged", Targets: []string{"channel_members", "channel_dispatch_intents"}, Category: "messaging", Rationale: "join_kind, preset_template_id, and origin_message_id merged into channel_members; join_notice_message_id merged into channel_dispatch_intents"},
	"task_work_delegations":                   {Disposition: "migrated_direct", Targets: []string{"task_work_delegations"}, Category: "tasks", Rationale: "Migrated 1:1 into Group B task_work_delegations preserving ordinal, allow_thread_messages, and artifact_versions_json"},
	"task_work_handbacks":                     {Disposition: "migrated_direct", Targets: []string{"task_work_handbacks"}, Category: "tasks", Rationale: "Migrated 1:1 into Group B task_work_handbacks preserving assignment, mandate, coordinator, and notice_message_id"},
	"task_work_reports":                       {Disposition: "migrated_direct", Targets: []string{"task_work_reports"}, Category: "tasks", Rationale: "Migrated 1:1 into Group B task_work_reports preserving delegation_id, worker_member_id, kind, ordinal, and delivery_id"},
	"thread_corrections":                      {Disposition: "migrated_direct", Targets: []string{"thread_corrections"}, Category: "threads", Rationale: "Migrated 1:1 into Group C thread_corrections preserving correction sequence, target_message_id, original/previous/effective threads, and question"},
}

type SourceTableAccounting struct {
	V48NonEmptyTablesTotal  int                       `json:"v48_non_empty_tables_total"`
	V48TotalRows            int                       `json:"v48_total_rows"`
	MigratedSourceTables    int                       `json:"migrated_source_tables_count"`
	MigratedSourceRows      int                       `json:"migrated_source_rows"`
	RetiredSourceTables     int                       `json:"explicitly_retired_source_tables_count"`
	RetiredSourceRows       int                       `json:"explicitly_retired_source_rows"`
	UnaccountedSourceTables []string                  `json:"unaccounted_source_tables"`
	UnaccountedSourceRows   int                       `json:"unaccounted_source_rows"`
	ZeroSilentDrops         bool                      `json:"zero_silent_drops"`
	PerTable                map[string]map[string]any `json:"per_table"`
}

func AuditV48SourceTables(v48DB *sql.DB) (SourceTableAccounting, error) {
	acc := SourceTableAccounting{
		UnaccountedSourceTables: []string{},
		PerTable:                map[string]map[string]any{},
	}
	rows, err := v48DB.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return acc, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return acc, err
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return acc, err
	}
	rows.Close()

	for _, t := range names {
		var cnt int
		quoted := strings.ReplaceAll(t, `"`, `""`)
		if err := v48DB.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, quoted)).Scan(&cnt); err != nil {
			return acc, err
		}
		if cnt == 0 {
			continue
		}
		acc.V48NonEmptyTablesTotal++
		acc.V48TotalRows += cnt
		rule, ok := v48SourceTableDisposition[t]
		if !ok {
			acc.UnaccountedSourceTables = append(acc.UnaccountedSourceTables, t)
			acc.UnaccountedSourceRows += cnt
			acc.PerTable[t] = map[string]any{
				"v48_rows":    cnt,
				"disposition": "UNACCOUNTED",
			}
			continue
		}
		if rule.Disposition == "explicitly_retired" {
			acc.RetiredSourceTables++
			acc.RetiredSourceRows += cnt
		} else {
			acc.MigratedSourceTables++
			acc.MigratedSourceRows += cnt
		}
		acc.PerTable[t] = map[string]any{
			"v48_rows":      cnt,
			"disposition":   rule.Disposition,
			"target_tables": rule.Targets,
			"category":      rule.Category,
			"rationale":     rule.Rationale,
		}
	}
	acc.ZeroSilentDrops = len(acc.UnaccountedSourceTables) == 0 && acc.UnaccountedSourceRows == 0
	return acc, nil
}
