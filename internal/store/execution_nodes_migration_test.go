package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestExecutionNodeLayoutMigratesR6AndPreservesArchivedProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw := legacyExecutionNodeFixture(t, path)
	_, err := raw.Exec(`
		INSERT INTO projects(id,workspace_id,name,root_path,created_at,archived_at)
		VALUES('original-project','workspace-default','旧项目','/repo','2026-12-04T00:00:00Z','2026-12-05T00:00:00Z');
		INSERT INTO channels(id,project_id,name,created_at,archived_at)
		VALUES('original-channel','original-project','旧频道','2026-12-04T00:00:00Z','2026-12-06T00:00:00Z');
		CREATE INDEX idx_fixture_archived_projects ON projects(archived_at);
	`)
	requireOK(t, err)
	reopened, err := Open(path)
	requireOK(t, err)
	nodeBefore := checkMigratedNodeProjection(t, reopened)
	requireOK(t, reopened.Close())
	reopened, err = Open(path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, reopened.Close()) })
	if nodeAfter := checkMigratedNodeProjection(t, reopened); nodeAfter != nodeBefore {
		t.Fatalf("重开后节点变化，原=%q 现=%q", nodeBefore, nodeAfter)
	}
}

func legacyExecutionNodeFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, raw.Close()) })
	raw.SetMaxOpenConns(1)
	_, err = raw.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; PRAGMA foreign_keys=ON`)
	requireOK(t, err)
	ddl := targetSchemaSQL
	start := strings.Index(ddl, "CREATE TABLE execution_nodes (")
	end := strings.Index(ddl, "CREATE TABLE agent_profiles (")
	if start < 0 || end <= start {
		t.Fatal("无法生成旧执行节点布局夹具")
	}
	ddl = ddl[:start] + ddl[end:]
	ddl = strings.ReplaceAll(ddl, "node_id TEXT NOT NULL,", "node_id TEXT NOT NULL DEFAULT 'local' CHECK(node_id = 'local'),")
	ddl = strings.Replace(ddl, ",\n    UNIQUE(id, node_id),\n    FOREIGN KEY(node_id) REFERENCES execution_nodes(id) ON DELETE RESTRICT", "", 1)
	ddl = strings.ReplaceAll(ddl, ",\n    FOREIGN KEY(project_id, node_id) REFERENCES projects(id, node_id) ON DELETE RESTRICT", "")
	ddl = strings.Replace(ddl, ",\n    PRIMARY KEY(node_id, resource_key)", "", 1)
	ddl = strings.Replace(ddl, "CREATE TABLE resource_claims (\n    node_id TEXT NOT NULL DEFAULT 'local' CHECK(node_id = 'local'),\n    resource_key TEXT NOT NULL", "CREATE TABLE resource_claims (\n    resource_key TEXT PRIMARY KEY NOT NULL", 1)
	start = strings.Index(ddl, "CREATE TRIGGER project_execution_node_immutable")
	end = strings.Index(ddl, "CREATE TRIGGER workspace_grants_no_delete")
	if start < 0 || end <= start {
		t.Fatal("无法移除新版本项目节点守卫")
	}
	ddl = ddl[:start] + ddl[end:]
	_, err = raw.Exec(ddl)
	requireOK(t, err)
	_, err = raw.Exec(`
		INSERT INTO schema_meta(key,value) VALUES('schema_family','target_v1'),('schema_revision','r6');
		INSERT INTO workspaces(id,name,is_default) VALUES('workspace-default','原工作区',1);
	`)
	requireOK(t, err)
	return raw
}

func checkMigratedNodeProjection(t *testing.T, db *Store) domain.ExecutionNodeID {
	t.Helper()
	var revision, projectArchived, channelArchived, index string
	var result domain.ExecutionNodeID
	requireOK(t, db.readDB.QueryRow(`SELECT value FROM schema_meta WHERE key='schema_revision'`).Scan(&revision))
	requireOK(t, db.readDB.QueryRow(`SELECT archived_at FROM projects WHERE id='original-project'`).Scan(&projectArchived))
	requireOK(t, db.readDB.QueryRow(`SELECT archived_at FROM channels WHERE id='original-channel'`).Scan(&channelArchived))
	requireOK(t, db.readDB.QueryRow(`SELECT name FROM sqlite_schema WHERE name='idx_fixture_archived_projects'`).Scan(&index))
	requireOK(t, db.View(t.Context(), func(r domain.Reader) error {
		var err error
		result, err = r.DefaultExecutionNode()
		if err != nil {
			return err
		}
		project, err := r.Project("original-project")
		if err == nil && (project.NodeID != result || project.RootPath != "/repo") {
			t.Fatalf("旧项目节点或路径变化，项目=%+v", project)
		}
		return err
	}))
	if revision != TargetSchemaRev || result != "local" || projectArchived != "2026-12-05T00:00:00Z" || channelArchived != "2026-12-06T00:00:00Z" || index != "idx_fixture_archived_projects" {
		t.Fatalf("迁移版次或原绑定异常，版=%s 节点=%s 项目归档=%s 频道归档=%s 索引=%s", revision, result, projectArchived, channelArchived, index)
	}
	return result
}
