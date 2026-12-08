package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

const legacyNodeSchemaRevision = "r6"

type nodeTableLayout struct {
	name    string
	columns string
}

var nodeMigrationTables = [...]nodeTableLayout{
	{"projects", "id,workspace_id,name,description,root_path,node_id,default_policy_tier,created_at"},
	{"workspace_grants", "id,project_id,channel_id,member_id,root,resolved_root,resource_key,scope,node_id,authorized_by,status,created_at,revoked_at,revoked_by"},
	{"resource_claims", "resource_key,project_id,channel_id,turn_id,attempt_id,holder_member_id,acquired_at"},
}

func hasExecutionNodeLayout(db schemaQueries, rev string) bool {
	legacy := rev == legacyNodeSchemaRevision
	for _, table := range nodeMigrationTables {
		columns, err := nodeTableColumns(db, table.name)
		if err != nil {
			return false
		}
		var strict, withoutRowID bool
		err = db.QueryRow(`SELECT strict,wr FROM pragma_table_list WHERE schema='main' AND type='table' AND name=?`, table.name).
			Scan(&strict, &withoutRowID)
		if err != nil || !strict || !withoutRowID {
			return false
		}
		expected := strings.Split(table.columns, ",")
		if table.name == "resource_claims" && !legacy {
			expected = append([]string{"node_id"}, expected...)
		}
		if table.name == "projects" {
			columns = slices.DeleteFunc(columns, func(column string) bool { return column == "archived_at" })
		}
		if !slices.Equal(columns, expected) {
			return false
		}
	}
	var primaryKey string
	err := db.QueryRow(`SELECT group_concat(name,',') FROM (
		SELECT name FROM pragma_table_info('resource_claims') WHERE pk>0 ORDER BY pk)`).Scan(&primaryKey)
	if err != nil {
		return false
	}
	for _, name := range []string{"projects", "workspace_grants"} {
		var defaultValue sql.NullString
		err := db.QueryRow(`SELECT dflt_value FROM pragma_table_info(?) WHERE name='node_id' AND "notnull"=1`, name).Scan(&defaultValue)
		if err != nil || defaultValue.Valid != legacy {
			return false
		}
		if legacy {
			var definition string
			err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='table' AND name=?`, name).Scan(&definition)
			if err != nil || defaultValue.String != "'local'" || !strings.Contains(definition, "CHECK(node_id = 'local')") {
				return false
			}
		}
	}
	var grantGuards bool
	err = db.QueryRow(`SELECT
		(SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND tbl_name='workspace_grants'
			AND name IN ('workspace_grants_no_delete','workspace_grants_no_unrevoke_or_core_mutate'))=2
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='index' AND tbl_name='workspace_grants'
			AND name='idx_workspace_grants_active_member_scope')`).Scan(&grantGuards)
	if err != nil || !grantGuards {
		return false
	}
	if legacy {
		return primaryKey == "resource_key" && !tableExists(db, "execution_nodes")
	}
	if primaryKey != "node_id,resource_key" {
		return false
	}
	var ready bool
	err = db.QueryRow(`SELECT
		(SELECT count(*) FROM execution_nodes WHERE is_default=1 AND trim(id)<>'')=1
		AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND tbl_name='projects' AND name='project_execution_node_immutable')
		AND EXISTS(SELECT 1 FROM pragma_foreign_key_list('projects')
			WHERE "table"='execution_nodes' AND "from"='node_id' AND "to"='id')
		AND EXISTS(SELECT id FROM pragma_foreign_key_list('workspace_grants')
			WHERE "table"='projects' GROUP BY id
			HAVING count(*)=2 AND sum("from"='project_id' AND "to"='id')=1 AND sum("from"='node_id' AND "to"='node_id')=1)
		AND EXISTS(SELECT id FROM pragma_foreign_key_list('resource_claims')
			WHERE "table"='projects' GROUP BY id
			HAVING count(*)=2 AND sum("from"='project_id' AND "to"='id')=1 AND sum("from"='node_id' AND "to"='node_id')=1)`).Scan(&ready)
	return err == nil && ready
}

func nodeTableColumns(db schemaQueries, name string) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_xinfo(?) ORDER BY cid`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			return nil, err
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func migrateTargetLayout(absPath string, syncMode SQLiteSyncMode) (err error) {
	syncPragma, err := syncMode.pragmaValue()
	if err != nil {
		return err
	}
	dsn := url.URL{
		Scheme: "file",
		Path:   absPath,
		RawQuery: fmt.Sprintf("mode=rw&_pragma=busy_timeout(5000)&_pragma=synchronous(%s)&_pragma=foreign_keys(0)&_pragma=legacy_alter_table(1)&_txlock=immediate",
			syncPragma),
	}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollbackErr := tx.Rollback(); !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, rollbackErr)
		}
	}()

	revision, err := inspectTargetSchema(tx)
	if err != nil {
		return err
	}
	if revision == TargetSchemaRev {
		return nil
	}
	if revision == legacyNodeSchemaRevision {
		if err := upgradeExecutionNodeLayout(tx); err != nil {
			return fmt.Errorf("迁移执行节点失败：%w", err)
		}
	}
	if revision == legacyNodeSchemaRevision || revision == scopeDeleteSourceRevision {
		if err := upgradeScopeDeletionLayout(tx); err != nil {
			return fmt.Errorf("迁移范围删除失败：%w", err)
		}
	}
	if revision == legacyNodeSchemaRevision || revision == scopeDeleteSourceRevision || revision == workspaceEffectsSourceRevision {
		if err := upgradeWorkspaceEffects(tx); err != nil {
			return fmt.Errorf("迁移工作区路径回执失败：%w", err)
		}
	}
	if err := upgradeWorkspaceMoveLayout(tx); err != nil {
		return fmt.Errorf("迁移工作区移动回执失败：%w", err)
	}
	if err := upgradeDelegationLayout(tx); err != nil {
		return fmt.Errorf("迁移任务委派目录失败：%w", err)
	}
	ic, fkCount, err := checkIntegrityAndFK(tx)
	if err != nil || ic != "ok" || fkCount != 0 {
		return fmt.Errorf("数据库迁移完整性校验失败（ic=%s fk=%d）：%v", ic, fkCount, err)
	}
	res, err := tx.Exec(`UPDATE schema_meta SET value=? WHERE key='schema_revision' AND value=?`, TargetSchemaRev, revision)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return fmt.Errorf("迁移未更新数据库版本（记录数=%d）：%v", count, err)
	}
	if _, err := inspectTargetSchema(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func upgradeExecutionNodeLayout(tx *sql.Tx) error {
	var nodeID string
	var nodeCount int
	if err := tx.QueryRow(`SELECT count(DISTINCT node_id),coalesce(min(node_id),'') FROM projects`).Scan(&nodeCount, &nodeID); err != nil {
		return err
	}
	if nodeCount > 1 {
		return errors.New("既有项目的执行节点不一致")
	}
	if nodeCount == 0 {
		nodeID = rand.Text()
	}
	for _, statement := range []struct{ start, end string }{
		{"CREATE TABLE execution_nodes (", "\n) STRICT, WITHOUT ROWID;"},
		{"CREATE UNIQUE INDEX idx_execution_nodes_default", ";"},
	} {
		ddl, err := nodeTargetDDL(statement.start, statement.end)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ddl); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO execution_nodes(id,is_default) VALUES(?,1)`, nodeID); err != nil {
		return err
	}
	for _, table := range nodeMigrationTables {
		if err := rebuildExecutionNodeTable(tx, table); err != nil {
			return fmt.Errorf("重建 %s 失败：%w", table.name, err)
		}
	}
	trigger, err := nodeTargetDDL("CREATE TRIGGER project_execution_node_immutable ", "END;")
	if err != nil {
		return err
	}
	_, err = tx.Exec(trigger)
	return err
}

func nodeTargetDDL(start, end string) (string, error) {
	_, remainder, ok := strings.Cut(targetSchemaSQL, start)
	if ok {
		body, _, found := strings.Cut(remainder, end)
		if found {
			return start + body + end, nil
		}
	}
	return "", fmt.Errorf("执行节点目标表定义缺失（%s）", strings.TrimSpace(start))
}

func rebuildExecutionNodeTable(tx *sql.Tx, table nodeTableLayout) error {
	start := "CREATE TABLE " + table.name + " ("
	ddl, err := nodeTargetDDL(start, "\n) STRICT, WITHOUT ROWID;")
	if err != nil {
		return err
	}
	stage := "nodes_r7_" + table.name
	if _, err := tx.Exec("CREATE TABLE " + stage + " (" + strings.TrimPrefix(ddl, start)); err != nil {
		return err
	}
	columns := strings.Split(table.columns, ",")
	if table.name == "projects" {
		old, err := nodeTableColumns(tx, table.name)
		if err != nil {
			return err
		}
		if slices.Contains(old, "archived_at") {
			target, err := nodeTableColumns(tx, stage)
			if err != nil {
				return err
			}
			if !slices.Contains(target, "archived_at") {
				if _, err := tx.Exec("ALTER TABLE " + stage + " ADD COLUMN archived_at TEXT"); err != nil {
					return err
				}
			}
			columns = append(columns, "archived_at")
		}
	}
	var expressions []string
	for _, column := range columns {
		expressions = append(expressions, "old."+column)
	}
	from := " FROM " + table.name + " AS old"
	if table.name == "resource_claims" {
		columns = append(columns, "node_id")
		expressions = append(expressions, "p.node_id")
		from += " JOIN projects AS p ON p.id=old.project_id"
	}
	var oldSize int64
	if err := tx.QueryRow("SELECT count(*) FROM " + table.name).Scan(&oldSize); err != nil {
		return err
	}
	copied, err := tx.Exec("INSERT INTO " + stage + "(" + strings.Join(columns, ",") + ") SELECT " + strings.Join(expressions, ",") + from)
	if err != nil {
		return err
	}
	if count, err := copied.RowsAffected(); err != nil || count != oldSize {
		return fmt.Errorf("执行节点迁移复制记录数不符（预期=%d 实际=%d）：%v", oldSize, count, err)
	}
	objects, err := executionNodeSchemaObjects(tx, table.name)
	if err != nil {
		return err
	}
	for _, query := range []string{"DROP TABLE " + table.name, "ALTER TABLE " + stage + " RENAME TO " + table.name} {
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	for _, statement := range objects {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func executionNodeSchemaObjects(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query(`SELECT sql FROM sqlite_schema WHERE tbl_name=? AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY type,name`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ddl []string
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return nil, err
		}
		ddl = append(ddl, statement)
	}
	return ddl, rows.Err()
}
