package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestStoreRejectsR6WithoutDecisionReporterSchema(t *testing.T) {
	const dropSchema = `DROP TRIGGER decision_reporters_supersede; DROP TABLE decision_reporters;`
	for _, tc := range []struct{ name, journal, ddl string }{
		{name: "missing_schema", journal: "delete", ddl: dropSchema},
		{name: "missing_schema_in_wal", journal: "wal", ddl: dropSchema},
		{name: "missing_current_index", journal: "delete", ddl: `DROP INDEX idx_decision_reporters_current;`},
		{name: "missing_supersede_trigger", journal: "delete", ddl: `DROP TRIGGER decision_reporters_supersede;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "target.db")
			db, err := Open(path)
			requireOK(t, err)
			requireOK(t, db.Close())

			broken, err := sql.Open("sqlite", path)
			requireOK(t, err)
			defer broken.Close()
			_, err = broken.Exec("PRAGMA journal_mode=" + tc.journal + "; PRAGMA wal_autocheckpoint=0;" + tc.ddl)
			requireOK(t, err)
			if tc.journal == "delete" {
				requireOK(t, broken.Close())
			}
			assertRejectedWithoutChanges(t, path, tc.journal == "wal")
		})
	}
}
