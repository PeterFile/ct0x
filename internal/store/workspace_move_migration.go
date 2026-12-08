package store

import (
	"database/sql"
	"fmt"
	"strings"
)

const (
	workspaceMoveSourceRevision   = "r9"
	workspaceDeleteSourceRevision = "r10"
)

func hasWorkspaceRenameLayout(db schemaQueries) bool {
	var ready bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo('workspace_operations')
		WHERE name='file_move_plan' AND type='TEXT')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE name='workspace_operations' AND type='table'
			AND instr(sql, '''create'', ''replace'', ''rename''')>0)`).Scan(&ready)
	return err == nil && ready
}

func hasWorkspaceMoveLayout(db schemaQueries) bool {
	var ready bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_xinfo('workspace_operations')
		WHERE name='file_move_plan' AND type='TEXT')
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE name='workspace_operations' AND type='table'
			AND instr(sql, '''create'', ''replace'', ''delete'', ''rename''')>0)`).Scan(&ready)
	return err == nil && ready
}

func upgradeWorkspaceMoveLayout(tx *sql.Tx) error {
	if hasWorkspaceMoveLayout(tx) {
		return nil
	}
	const table, stage = "workspace_operations", "workspace_operations_r11"
	ddl, err := nodeTargetDDL("CREATE TABLE "+table+" (", "\n) STRICT;")
	if err != nil {
		return err
	}
	objects, err := executionNodeSchemaObjects(tx, table)
	if err != nil {
		return err
	}
	columns, err := nodeTableColumns(tx, table)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(strings.Replace(ddl, "CREATE TABLE "+table, "CREATE TABLE "+stage, 1)); err != nil {
		return err
	}
	selectExprs := make([]string, len(columns))
	for i, col := range columns {
		if col == "file_move_plan" {
			selectExprs[i] = `CASE WHEN kind='rename' AND file_move_plan IS NOT NULL AND json_extract(file_move_plan,'$.Kind') IS NULL THEN json_set(file_move_plan,'$.Kind','rename') ELSE file_move_plan END`
		} else {
			selectExprs[i] = col
		}
	}
	list := strings.Join(columns, ",")
	selectList := strings.Join(selectExprs, ",")
	if _, err := tx.Exec(`INSERT INTO ` + stage + `(` + list + `) SELECT ` + selectList + ` FROM ` + table); err != nil {
		return err
	}
	var exact bool
	if err := tx.QueryRow(`SELECT (SELECT count(*) FROM ` + table + `)=(SELECT count(*) FROM ` + stage + `)`).Scan(&exact); err != nil {
		return err
	}
	if !exact {
		return fmt.Errorf("迁移前后工作区操作记录数不一致")
	}
	for _, statement := range append([]string{`DROP TABLE ` + table, `ALTER TABLE ` + stage + ` RENAME TO ` + table}, objects...) {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}
