package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

const delegationWriteSourceRevision = "r11"

func hasDelegationWriteLayout(db schemaQueries) bool {
	delegationCols, err := nodeTableColumns(db, "task_work_delegations")
	if err != nil {
		return false
	}
	dirCols, err := nodeTableColumns(db, "task_delegation_directory_reads")
	if err != nil {
		return false
	}
	return slices.Contains(delegationCols, "parent_delegation_id") &&
		slices.Contains(delegationCols, "delegator_member_id") &&
		slices.Contains(delegationCols, "depth") &&
		slices.Contains(dirCols, "resolved_root") &&
		slices.Contains(dirCols, "node_id") &&
		slices.Contains(dirCols, "writable") &&
		tableExists(db, "turn_execution_roots")
}

func upgradeDelegationLayout(tx *sql.Tx) error {
	if hasDelegationWriteLayout(tx) {
		return nil
	}
	if err := upgradeDelegationTable(tx); err != nil {
		return err
	}
	if err := upgradeDelegationDirectoryTable(tx); err != nil {
		return err
	}
	return ensureTurnExecutionRootsTable(tx)
}

func upgradeDelegationTable(tx *sql.Tx) error {
	const table, stage = "task_work_delegations", "task_work_delegations_r12"
	cols, err := nodeTableColumns(tx, table)
	if err != nil {
		return err
	}
	if !slices.Contains(cols, "delegator_member_id") {
		ddl, err := nodeTargetDDL("CREATE TABLE "+table+" (", "\n) STRICT, WITHOUT ROWID;")
		if err != nil {
			return err
		}
		objects, err := executionNodeSchemaObjects(tx, table)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(strings.Replace(ddl, "CREATE TABLE "+table, "CREATE TABLE "+stage, 1)); err != nil {
			return err
		}
		targetCols := append(slices.Clone(cols), "parent_delegation_id", "delegator_member_id", "depth")
		selectCols := append(slices.Clone(cols), "NULL", "owner_member_id", "1")
		if _, err := tx.Exec(`INSERT INTO ` + stage + `(` + strings.Join(targetCols, ",") + `) SELECT ` +
			strings.Join(selectCols, ",") + ` FROM ` + table); err != nil {
			return err
		}
		var exact bool
		if err := tx.QueryRow(`SELECT (SELECT count(*) FROM ` + table + `)=(SELECT count(*) FROM ` + stage + `)`).Scan(&exact); err != nil {
			return err
		}
		if !exact {
			return fmt.Errorf("迁移前后任务委派记录数不一致")
		}
		for _, stmt := range append([]string{`DROP TABLE ` + table, `ALTER TABLE ` + stage + ` RENAME TO ` + table}, objects...) {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS idx_task_work_delegations_parent ON task_work_delegations(parent_delegation_id) WHERE parent_delegation_id IS NOT NULL`)
	return err
}

func upgradeDelegationDirectoryTable(tx *sql.Tx) error {
	const table, stage = "task_delegation_directory_reads", "task_delegation_directory_reads_r12"
	ddl, err := nodeTargetDDL("CREATE TABLE "+table+" (", "\n) STRICT, WITHOUT ROWID;")
	if err != nil {
		return err
	}
	if !tableExists(tx, table) {
		if _, err := tx.Exec(ddl); err != nil {
			return err
		}
	} else {
		cols, err := nodeTableColumns(tx, table)
		if err != nil {
			return err
		}
		if !slices.Contains(cols, "writable") {
			objects, err := executionNodeSchemaObjects(tx, table)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(strings.Replace(ddl, "CREATE TABLE "+table, "CREATE TABLE "+stage, 1)); err != nil {
				return err
			}
			targetCols := append(slices.Clone(cols), "resolved_root", "node_id", "writable")
			selectCols := append(slices.Clone(cols),
				`CASE WHEN relative_path='.' THEN parent_root ELSE rtrim(parent_root,'/')||'/'||relative_path END`,
				`COALESCE((SELECT node_id FROM workspace_grants g WHERE g.id=`+table+`.grant_id),'local')`,
				`0`)
			if _, err := tx.Exec(`INSERT INTO ` + stage + `(` + strings.Join(targetCols, ",") + `) SELECT ` +
				strings.Join(selectCols, ",") + ` FROM ` + table); err != nil {
				return err
			}
			var exact bool
			if err := tx.QueryRow(`SELECT (SELECT count(*) FROM ` + table + `)=(SELECT count(*) FROM ` + stage + `)`).Scan(&exact); err != nil {
				return err
			}
			if !exact {
				return fmt.Errorf("迁移前后委派目录记录数不一致")
			}
			for _, stmt := range append([]string{`DROP TABLE ` + table, `ALTER TABLE ` + stage + ` RENAME TO ` + table}, objects...) {
				if _, err := tx.Exec(stmt); err != nil {
					return err
				}
			}
		}
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS task_delegation_directory_reads_grant ON task_delegation_directory_reads(grant_id)`,
		`CREATE TRIGGER IF NOT EXISTS task_delegation_directory_read_immutable BEFORE UPDATE ON task_delegation_directory_reads BEGIN SELECT RAISE(ABORT, 'delegated directory reads are immutable'); END`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func ensureTurnExecutionRootsTable(tx *sql.Tx) error {
	if !tableExists(tx, "turn_execution_roots") {
		ddl, err := nodeTargetDDL("CREATE TABLE turn_execution_roots (", "\n) STRICT, WITHOUT ROWID;")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ddl); err != nil {
			return err
		}
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_turn_execution_roots_node ON turn_execution_roots(node_id, resource_key)`,
		`CREATE TRIGGER IF NOT EXISTS turn_execution_roots_immutable BEFORE UPDATE ON turn_execution_roots BEGIN SELECT RAISE(ABORT, 'turn execution roots are immutable'); END`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}
