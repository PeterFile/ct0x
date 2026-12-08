package store

import "database/sql"

func initializeDelegationDirectories(db *sql.DB) error {
	if hasDelegationWriteLayout(db) {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS task_delegation_directory_reads (
		delegation_id TEXT NOT NULL PRIMARY KEY REFERENCES task_work_delegations(id) ON DELETE CASCADE,
		grant_id TEXT NOT NULL REFERENCES workspace_grants(id) ON DELETE CASCADE,
		relative_path TEXT NOT NULL CHECK(relative_path <> ''),
		parent_root TEXT NOT NULL CHECK(parent_root <> ''),
		parent_key TEXT NOT NULL CHECK(parent_key LIKE 'workspace:%'),
		root_key TEXT NOT NULL CHECK(root_key LIKE 'workspace:%')
	) STRICT, WITHOUT ROWID;
	CREATE INDEX IF NOT EXISTS task_delegation_directory_reads_grant ON task_delegation_directory_reads(grant_id);
	CREATE TRIGGER IF NOT EXISTS task_delegation_directory_read_immutable
	BEFORE UPDATE ON task_delegation_directory_reads
	BEGIN SELECT RAISE(ABORT, 'delegated directory reads are immutable'); END;`); err != nil {
		return err
	}
	return tx.Commit()
}
