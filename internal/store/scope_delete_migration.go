package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed scope_delete_schema.sql
var scopeDeleteSchema string

const scopeDeleteSourceRevision = "r7"

const scopePurgePermits = `CREATE TABLE scope_purge_permits (
	receipt TEXT PRIMARY KEY NOT NULL REFERENCES audit_events(id) ON DELETE RESTRICT,
	project_id TEXT NOT NULL,
	channel_id TEXT NOT NULL
) STRICT, WITHOUT ROWID;`

const scopePurgeGuard = `EXISTS(
	SELECT 1 FROM scope_purge_permits permit JOIN audit_events receipt
	ON receipt.id=permit.receipt AND receipt.project_id=permit.project_id
	AND COALESCE(receipt.channel_id,'')=permit.channel_id
	AND receipt.actor_id='user' AND receipt.event_type='scope_hard_deleted'
	WHERE `

const auditActiveScopeGuard = `CREATE TRIGGER audit_active_scope BEFORE INSERT ON audit_events
WHEN (NEW.project_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM projects WHERE id=NEW.project_id))
	OR (NEW.channel_id IS NOT NULL AND NOT EXISTS(
		SELECT 1 FROM channels WHERE id=NEW.channel_id AND project_id=NEW.project_id))
BEGIN SELECT RAISE(ABORT, 'an audit scope must exist at event creation'); END;`

func hasScopeDeletionLayout(db schemaQueries) bool {
	var ready bool
	err := db.QueryRow(`SELECT
		NOT EXISTS(SELECT 1 FROM scope_purge_permits)
		AND (SELECT count(*) FROM sequence_high_water
			WHERE name IN ('messages','workspace_operations','thread_corrections'))=3
		AND (SELECT count(*) FROM sqlite_schema WHERE type='trigger'
			AND name IN ('audit_active_scope','record_project_identity','record_channel_identity',
				'task_dependencies_source_loss','artifact_read_grants_source_loss',
				'keep_messages_sequence','keep_workspace_operations_sequence','keep_thread_corrections_sequence'))=8
		AND EXISTS(SELECT 1 FROM pragma_foreign_key_list('audit_events') WHERE "table"='audit_channels')
		AND EXISTS(SELECT 1 FROM pragma_table_xinfo('idempotency_keys') WHERE name='erased_by')
		AND NOT EXISTS(SELECT 1 FROM projects p WHERE NOT EXISTS(SELECT 1 FROM audit_projects a WHERE a.project_id=p.id))
		AND NOT EXISTS(SELECT 1 FROM channels c WHERE NOT EXISTS(
			SELECT 1 FROM audit_channels a WHERE a.project_id=c.project_id AND a.channel_id=c.id))`).Scan(&ready)
	return err == nil && ready
}

func upgradeScopeDeletionLayout(tx *sql.Tx) error {
	if _, err := tx.Exec(scopeDeleteSchema); err != nil {
		return err
	}
	for _, table := range []string{"audit_events", "task_dependencies", "artifact_read_grants"} {
		if err := replaceScopeTable(tx, table); err != nil {
			return fmt.Errorf("重建范围表 %s：%w", table, err)
		}
	}
	for _, statement := range []string{
		scopePurgePermits, auditActiveScopeGuard,
		`ALTER TABLE idempotency_keys ADD COLUMN erased_by TEXT REFERENCES audit_events(id) ON DELETE RESTRICT
			CHECK(erased_by IS NULL OR result_json IS 'null')`,
	} {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	for _, name := range []string{"messages", "reviews", "mandates", "workspace_grants", "artifact_read_grants"} {
		if err := replaceScopeTrigger(tx, name+"_no_delete", "BEGIN SELECT",
			"WHEN NOT "+scopePurgeGuard+`permit.project_id=OLD.project_id
			AND (permit.channel_id='' OR permit.channel_id=OLD.channel_id)) BEGIN SELECT`); err != nil {
			return err
		}
	}
	if err := replaceScopeTrigger(tx, "artifact_read_grants_no_unrevoke_or_core_mutate", "WHEN OLD.status = 'revoked'",
		`WHEN (OLD.status='revoked' AND NOT(NEW.status='revoked' AND NEW.revoked_at IS OLD.revoked_at
			AND OLD.source_loss_receipt IS NULL AND NEW.source_loss_receipt IS NOT NULL))`); err != nil {
		return err
	}
	for _, table := range []string{"task_dependencies", "artifact_read_grants"} {
		if _, err := tx.Exec(`CREATE TRIGGER ` + table + `_source_loss BEFORE UPDATE ON ` + table + `
			WHEN OLD.source_loss_receipt IS NOT NULL
				OR (NEW.source_loss_receipt IS NOT NULL AND NOT ` + scopePurgeGuard + `
					permit.receipt=NEW.source_loss_receipt AND permit.project_id=OLD.source_project_id
					AND (permit.channel_id='' OR permit.channel_id=OLD.source_channel_id)))
			BEGIN SELECT RAISE(ABORT, 'the deleted source receipt is immutable'); END;
			CREATE TRIGGER ` + table + `_new_source_loss BEFORE INSERT ON ` + table + `
			WHEN NEW.source_loss_receipt IS NOT NULL
			BEGIN SELECT RAISE(ABORT, 'a new record requires an existing source'); END;`); err != nil {
			return err
		}
	}
	for _, table := range []string{"messages", "workspace_operations", "thread_corrections"} {
		if _, err := tx.Exec(`INSERT INTO sequence_high_water(name,value)
			SELECT '` + table + `',COALESCE(MAX(sequence),0) FROM ` + table + `;
			CREATE TRIGGER keep_` + table + `_sequence AFTER INSERT ON ` + table + `
			BEGIN UPDATE sequence_high_water SET value=max(value,NEW.sequence) WHERE name='` + table + `'; END;`); err != nil {
			return err
		}
	}
	return nil
}

func replaceScopeTable(tx *sql.Tx, table string) error {
	objects, err := executionNodeSchemaObjects(tx, table)
	if err != nil {
		return err
	}
	columns, err := nodeTableColumns(tx, table)
	if err != nil {
		return err
	}
	stage := "scope_r8_" + table
	list := strings.Join(columns, ",")
	if _, err := tx.Exec(`INSERT INTO ` + stage + `(` + list + `) SELECT ` + list + ` FROM ` + table); err != nil {
		return err
	}
	var sameSize bool
	if err := tx.QueryRow(`SELECT (SELECT count(*) FROM ` + table + `)=(SELECT count(*) FROM ` + stage + `)`).Scan(&sameSize); err != nil {
		return err
	}
	if !sameSize {
		return fmt.Errorf("迁移前后记录数不一致")
	}
	for _, sql := range append([]string{`DROP TABLE ` + table, `ALTER TABLE ` + stage + ` RENAME TO ` + table}, objects...) {
		if _, err := tx.Exec(sql); err != nil {
			return err
		}
	}
	return nil
}

func replaceScopeTrigger(tx *sql.Tx, name, old, new string) error {
	var ddl string
	if err := tx.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='trigger' AND name=?`, name).Scan(&ddl); err != nil {
		return err
	}
	if strings.Count(ddl, old) != 1 {
		return fmt.Errorf("触发器 %s 的源定义不兼容", name)
	}
	if _, err := tx.Exec("DROP TRIGGER " + name); err != nil {
		return err
	}
	_, err := tx.Exec(strings.Replace(ddl, old, new, 1))
	return err
}
